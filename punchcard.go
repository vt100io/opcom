package opcom

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vt100io/opcom/status"
	"github.com/vt100io/opcom/tailnet"
)

// Punchcard is what Punchcard said about builds and audits. opcom joins it
// with what the machines run: an audit is of a binary, and unit deploys
// only binaries byte-identical to Punchcard's, so the checksum in a deploy
// record names the audit of what runs.
type Punchcard struct {
	AskedAt time.Time
	Builds  []Build // newest first
	Audits  []Audit // the newest audit of each artifact
}

// Build and Audit are the parts of Punchcard's records opcom uses; its
// /api/builds and /api/audits send more.
type Build struct {
	ID       string            `json:"id,omitempty"` // the build log's ID
	Repo     string            `json:"repo"`
	Event    string            `json:"event"` // push, pull_request, nightly or first
	Branch   string            `json:"branch,omitempty"`
	PR       int               `json:"pr,omitempty"`
	SHA      string            `json:"sha,omitempty"`
	Who      string            `json:"who,omitempty"`
	Result   string            `json:"result,omitempty"` // empty while queued or running
	Queued   time.Time         `json:"queued,omitzero"`
	Started  time.Time         `json:"started,omitzero"`
	Finished time.Time         `json:"finished,omitzero"`
	Binaries map[string]string `json:"binaries,omitempty"` // bin/<name> → SHA-256
}

// Live is what Punchcard is doing right now: the build that runs and the
// ones that wait. Known is false when Punchcard is older than /api/state.
type Live struct {
	AskedAt time.Time
	Known   bool
	Running *Build
	Queue   []Build // oldest first
}

type Audit struct {
	Repo     string    `json:"repo"`
	SHA      string    `json:"sha"`
	Artifact string    `json:"artifact"`
	SHA256   string    `json:"sha256"`
	Scanner  string    `json:"scanner,omitempty"`
	Checked  time.Time `json:"checked"`
	Findings []Finding `json:"findings,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// Finding is one known vulnerability, shaped after OSV whatever the
// language: Reach says how close the binary comes to it.
type Finding struct {
	ID        string   `json:"id"`
	Aliases   []string `json:"aliases,omitempty"`
	Summary   string   `json:"summary,omitempty"`
	Ecosystem string   `json:"ecosystem"`
	Package   string   `json:"package"`
	Version   string   `json:"version"`
	Fixed     string   `json:"fixed,omitempty"`
	Reach     string   `json:"reach"` // called, imported or required
}

// Called is a vulnerability the running code reaches: the only kind that
// asks something of you. Imported and required ones are context.
func (f Finding) Called() bool { return f.Reach == "called" }

const punchcardAPIVersion = 1

// punchcardClient dials Punchcard at addr ("machine:port") over the
// tailnet. The caller closes its idle connections when done: the transport
// ends there, and its connection shouldn't outlive it.
func punchcardClient(ctx context.Context, tn tailnet.Tailnet, addr string) (*http.Client, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("punchcard %q: %w", addr, err)
	}
	peers, err := tn.Peers(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(peers, func(p tailnet.Peer) bool { return strings.EqualFold(p.Hostname, host) })
	if i < 0 {
		return nil, fmt.Errorf("punchcard: no machine %q in the tailnet", host)
	}
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return tn.Dial(ctx, peers[i], port) },
	}}, nil
}

// AskPunchcardLive reads what Punchcard is building right now. A Punchcard
// without /api/state isn't an error: Live.Known says so.
func AskPunchcardLive(ctx context.Context, tn tailnet.Tailnet, addr string) (Live, error) {
	client, err := punchcardClient(ctx, tn, addr)
	if err != nil {
		return Live{}, err
	}
	defer client.CloseIdleConnections()
	live := Live{AskedAt: time.Now()}
	var s struct {
		Version int
		Running *Build
		Queue   []Build
	}
	err = getJSON(ctx, client, "http://"+addr+"/api/state", &s.Version, &s)
	if errors.Is(err, errNotThere) {
		return live, nil
	}
	if err != nil {
		return live, err
	}
	live.Known, live.Running, live.Queue = true, s.Running, s.Queue
	return live, nil
}

// maxLog is as much of a build log as opcom reads: the end is what matters,
// and a runaway build shouldn't fill opcom's memory.
const maxLog = 4 << 20

// AskPunchcardLog reads build id's log from Punchcard, as far as it's
// written: a running build's log grows while it runs.
func AskPunchcardLog(ctx context.Context, tn tailnet.Tailnet, addr, id string) (string, error) {
	client, err := punchcardClient(ctx, tn, addr)
	if err != nil {
		return "", err
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/builds/"+url.PathEscape(id), nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("punchcard: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("punchcard: no log for build %s (logs are pruned after a while)", id)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("punchcard: log %s: %s", id, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxLog))
	return string(b), err
}

// AskPunchcard reads builds and audits from Punchcard at addr
// ("machine:port") over the tailnet.
func AskPunchcard(ctx context.Context, tn tailnet.Tailnet, addr string) (Punchcard, error) {
	client, err := punchcardClient(ctx, tn, addr)
	if err != nil {
		return Punchcard{}, err
	}
	defer client.CloseIdleConnections()
	pc := Punchcard{AskedAt: time.Now()}
	var b struct {
		Version int
		Builds  []Build
	}
	if err := getJSON(ctx, client, "http://"+addr+"/api/builds?n=500", &b.Version, &b); err != nil {
		return pc, err
	}
	var a struct {
		Version int
		Audits  []Audit
	}
	if err := getJSON(ctx, client, "http://"+addr+"/api/audits", &a.Version, &a); err != nil {
		return pc, err
	}
	pc.Builds, pc.Audits = b.Builds, a.Audits
	return pc, nil
}

// errNotThere is a path this Punchcard doesn't have (yet): a 404, or the
// 405 an older Punchcard's webhook handler gives any GET it doesn't know.
var errNotThere = errors.New("not there")

func getJSON(ctx context.Context, c *http.Client, url string, version *int, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("punchcard: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return fmt.Errorf("punchcard: %s: %w", url, errNotThere)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("punchcard: %s says %s", url, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("punchcard: reading %s: %w", url, err)
	}
	if *version != punchcardAPIVersion {
		return fmt.Errorf("punchcard: %s is version %d, opcom reads %d", url, *version, punchcardAPIVersion)
	}
	return nil
}

// Security is what's known about the vulnerabilities in what an app runs.
type Security struct {
	// Audit is the newest audit of the running binary; nil when Punchcard
	// has none: built before Punchcard kept binaries, or not by Punchcard.
	Audit *Audit
	// Called is the audit's findings the running code reaches.
	Called []Finding
	// Fix is the newest passed build of the same repo, newer than what
	// runs, whose audit has none of Called: deploying it fixes them. Nil
	// when there's no such build yet.
	Fix *Build
	// Behind is a newer passed build of the same binary, not deployed yet,
	// vulnerable or not (see Punchcard.Behind). It lives here because it
	// comes from the same records, joined the same way.
	Behind *Build
}

// SecurityOf finds the audit of what app runs, by the checksum of the
// binary unit deployed, and a newer build that doesn't have its called
// findings. Only by checksum: a commit doesn't say which repo it's in, and
// a binary not built by Punchcard isn't the binary Punchcard audited. A
// deploy record without a checksum (from before unit's CI gate) is
// simply not audited.
func (pc Punchcard) SecurityOf(app status.App) Security {
	s := Security{Behind: pc.Behind(app)}
	sum := runningSHA256(app)
	if sum == "" {
		return s
	}
	i := slices.IndexFunc(pc.Audits, func(a Audit) bool { return a.SHA256 == sum })
	if i < 0 {
		return s
	}
	run := pc.Audits[i]
	s.Audit = &run
	for _, f := range run.Findings {
		if f.Called() {
			s.Called = append(s.Called, f)
		}
	}
	if len(s.Called) == 0 {
		return s
	}
	// The builds of the same repo that finished after the running one,
	// newest first, whose audit of the same artifact is clean of Called.
	ranAt := time.Time{}
	for _, b := range pc.Builds {
		if b.Repo == run.Repo && b.SHA == run.SHA {
			ranAt = b.Finished
			break
		}
	}
	for _, b := range pc.Builds {
		if b.Repo != run.Repo || b.Result != "passed" || b.Event == "pull_request" || !b.Finished.After(ranAt) || b.SHA == run.SHA {
			continue
		}
		j := slices.IndexFunc(pc.Audits, func(a Audit) bool { return a.Repo == b.Repo && a.SHA == b.SHA && a.Artifact == run.Artifact })
		if j < 0 || pc.Audits[j].Error != "" || hasAny(pc.Audits[j].Findings, s.Called) {
			continue
		}
		fix := b
		s.Fix = &fix
		break
	}
	return s
}

// Behind is the newest passed build of the repo an app runs from that
// wrote a different binary of the same name, after the one that runs: a
// build waiting to be deployed. Nil when what runs is the newest, or when
// Punchcard doesn't know the running binary. Pull requests don't count;
// nightly rebuilds of the same commit write the same bytes and don't
// either.
func (pc Punchcard) Behind(app status.App) *Build {
	sum := runningSHA256(app)
	if sum == "" {
		return nil
	}
	var repo, artifact string
	var ranAt time.Time
	for _, b := range pc.Builds { // newest first: the oldest match is when it was first built
		for name, s := range b.Binaries {
			if s == sum && b.Event != "pull_request" {
				repo, artifact, ranAt = b.Repo, name, b.Finished
			}
		}
	}
	if repo == "" {
		i := slices.IndexFunc(pc.Audits, func(a Audit) bool { return a.SHA256 == sum })
		if i < 0 {
			return nil
		}
		repo, artifact = pc.Audits[i].Repo, pc.Audits[i].Artifact
	}
	for _, b := range pc.Builds {
		if b.Repo != repo || b.Result != "passed" || b.Event == "pull_request" || !b.Finished.After(ranAt) {
			continue
		}
		if s := b.Binaries[artifact]; s != "" && s != sum {
			newer := b
			return &newer
		}
	}
	return nil
}

// runningSHA256 is the checksum unit recorded for the release that runs.
func runningSHA256(app status.App) string {
	for _, d := range app.Deploys {
		if d.Version == app.Release && d.Result == "live" {
			return d.SHA256
		}
	}
	return ""
}

func hasAny(fs, of []Finding) bool {
	for _, f := range fs {
		if slices.ContainsFunc(of, func(o Finding) bool { return o.ID == f.ID }) {
			return true
		}
	}
	return false
}

// Bumps is what to upgrade for Called when no build fixes them yet: each
// package once, to the highest version that fixes all of its findings.
// A finding without a fixed version yet is listed with Fixed "".
func (s Security) Bumps() []Finding {
	var out []Finding
	for _, f := range s.Called {
		i := slices.IndexFunc(out, func(o Finding) bool { return o.Ecosystem == f.Ecosystem && o.Package == f.Package })
		switch {
		case i < 0:
			out = append(out, f)
		case f.Fixed == "" || out[i].Fixed == "":
			out[i].Fixed = ""
		case compareVersions(f.Fixed, out[i].Fixed) > 0:
			out[i].Fixed = f.Fixed
		}
	}
	return out
}

// compareVersions compares "v0.45.0", "1.27.5", "2.31.0rc1" number by
// number, and what isn't a number as text.
func compareVersions(a, b string) int {
	split := func(s string) []string {
		return strings.FieldsFunc(strings.TrimPrefix(s, "v"), func(r rune) bool { return r == '.' || r == '-' || r == '+' })
	}
	pa, pb := split(a), split(b)
	for i := range max(len(pa), len(pb)) {
		var x, y string
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		nx, ex := strconv.Atoi(x)
		ny, ey := strconv.Atoi(y)
		var c int
		if ex == nil && ey == nil {
			c = cmp.Compare(nx, ny)
		} else {
			c = strings.Compare(x, y)
		}
		if c != 0 {
			return c
		}
	}
	return 0
}
