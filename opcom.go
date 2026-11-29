// Package opcom keeps watch over a fleet: it asks every machine in the
// tailnet what it looks like right now, and compares the answers with what
// you declared: which declared machines answer, which are missing, and which
// machines nobody declared. With Punchcard it also shows builds and audits,
// joined with what each machine runs.
//
// It asks; it never acts. It needs no SSH and no secrets, only the tailnet,
// each machine's read-only unit-status (github.com/vt100io/unit) and
// Punchcard's read-only API.
package opcom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vt100io/opcom/status"
	"github.com/vt100io/opcom/tailnet"
)

// Fleet is what you declared, as data: opcom reads it as JSON from whatever
// declares your machines (infra's `go run . fleet`), and imports none of it.
// It may be empty: then opcom shows the tailnet as it is, with nothing to
// compare against.
type Fleet struct {
	Machines []Selector `json:"machines"`
	// Punchcard is where Punchcard serves builds and audits on the
	// tailnet, as "machine:port": "vt100:8081". Empty means no Punchcard.
	Punchcard string `json:"punchcard,omitempty"`
}

// Selector names machines the way smed does: one host by name, or every
// machine with a tag. Exactly one of Host and Tag is set.
type Selector struct {
	Host string `json:"host,omitempty"`
	Tag  string `json:"tag,omitempty"` // without "tag:"
}

// Host selects one machine by name.
func Host(name string) Selector { return Selector{Host: name} }

// Tag selects every machine with the tag.
func Tag(tag string) Selector { return Selector{Tag: tag} }

// State is what opcom learned about one machine.
type State string

const (
	Answered    State = "answered"
	Failing     State = "error"             // the responder answered, with an error
	NoResponder State = "no responder"      // the machine refused the connection
	Silent      State = "silent"            // no answer in time
	Offline     State = "offline"           // in the tailnet, but offline
	Missing     State = "declared, missing" // declared, but no such machine in the tailnet
)

// Machine is one row of the inventory.
type Machine struct {
	Name     string
	Tags     []string
	Declared []string // the selectors that pick it, as Host("x") or Tag("y")
	State    State
	Report   *status.Report
	Err      string
}

// Inventory is the whole answer.
type Inventory struct {
	AskedAt  time.Time
	Machines []Machine
	// Personal is how many untagged, undeclared devices were left alone.
	// Tailscale tags mark servers; laptops and phones aren't asked.
	Personal int
}

// Timeout is how long a machine gets to answer.
const Timeout = 3 * time.Second

// Ask asks every machine that matters: tagged ones, and any you declared.
func Ask(ctx context.Context, tn tailnet.Tailnet, fleet Fleet) (Inventory, error) {
	inv := Inventory{AskedAt: time.Now()}
	peers, err := tn.Peers(ctx)
	if err != nil {
		return inv, err
	}
	matched := map[int]bool{} // index into fleet.Machines that matched at least one peer
	for _, p := range peers {
		if p.DNSName == "" {
			continue // not a machine: Tailscale's own funnel ingress nodes
		}
		m := Machine{Name: p.Hostname, Tags: p.Tags}
		for i, h := range fleet.Machines {
			if selects(h, p) {
				m.Declared = append(m.Declared, describe(h))
				matched[i] = true
			}
		}
		if len(p.Tags) == 0 && len(m.Declared) == 0 {
			inv.Personal++
			continue
		}
		if !p.Online {
			m.State = Offline
		}
		inv.Machines = append(inv.Machines, m)
	}
	for i, h := range fleet.Machines {
		if matched[i] {
			continue
		}
		name := h.Host
		if name == "" {
			name = "tag:" + h.Tag
		}
		inv.Machines = append(inv.Machines, Machine{Name: name, Declared: []string{describe(h)}, State: Missing})
	}

	byName := map[string]tailnet.Peer{}
	for _, p := range peers {
		byName[p.Hostname] = p
	}
	var wg sync.WaitGroup
	for i := range inv.Machines {
		m := &inv.Machines[i]
		if m.State != "" {
			continue
		}
		wg.Go(func() { ask(ctx, tn, byName[m.Name], m) })
	}
	wg.Wait()
	slices.SortStableFunc(inv.Machines, func(a, b Machine) int { return strings.Compare(a.Name, b.Name) })
	return inv, nil
}

func ask(ctx context.Context, tn tailnet.Tailnet, p tailnet.Peer, m *Machine) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return tn.Dial(ctx, p, status.Port)
		},
	}}
	// The transport lives for this one question, so its kept-alive
	// connection would be left open, on both ends, for as long as watch runs.
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+p.Hostname+"/", nil)
	if err != nil {
		m.State, m.Err = Failing, err.Error()
		return
	}
	resp, err := client.Do(req)
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		m.State = NoResponder
		return
	case err != nil:
		m.State, m.Err = Silent, err.Error()
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		m.State, m.Err = Failing, resp.Status
		return
	}
	var rep status.Report
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		m.State, m.Err = Failing, "unreadable answer: "+err.Error()
		return
	}
	if rep.Version != status.Version {
		m.State, m.Err = Failing, fmt.Sprintf("speaks version %d, opcom reads %d", rep.Version, status.Version)
		return
	}
	m.State, m.Report = Answered, &rep
}

func selects(h Selector, p tailnet.Peer) bool {
	if h.Host != "" {
		return p.Hostname == h.Host
	}
	return slices.Contains(p.Tags, "tag:"+h.Tag)
}

func describe(h Selector) string {
	if h.Host != "" {
		return fmt.Sprintf("Host(%q)", h.Host)
	}
	return fmt.Sprintf("Tag(%q)", h.Tag)
}
