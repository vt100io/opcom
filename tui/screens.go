package tui

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/vt100io/opcom"
)

// brokenBuilds is, per repo, its newest build of the default branch if
// that one failed: a repo that's red now, not one that was red once.
// Pull requests are someone's work in progress, and dropped builds never ran.
func brokenBuilds(pc opcom.Punchcard) []opcom.Build {
	seen := map[string]bool{}
	var out []opcom.Build
	for _, b := range pc.Builds { // newest first
		if b.Event == "pull_request" || b.Result == "" || b.Result == "dropped" || seen[b.Repo] {
			continue
		}
		seen[b.Repo] = true
		if b.Result != "passed" {
			out = append(out, b)
		}
	}
	return out
}

// maxCIBuilds is how many finished builds the CI screen lists.
const maxCIBuilds = 40

// ciBuilds is the CI screen's list of finished builds, newest first.
func (m Model) ciBuilds() []opcom.Build {
	if m.pc == nil {
		return nil
	}
	var out []opcom.Build
	for _, b := range m.pc.Builds {
		if b.Result == "" || b.Result == "dropped" {
			continue
		}
		out = append(out, b)
		if len(out) == maxCIBuilds {
			break
		}
	}
	return out
}

// tabs is the tmux-like bar of screens, each with a mark when it has
// something for you: ● while CI builds, ! or ✗ when a screen needs you.
func (m Model) tabs() string {
	marks := [screens]string{}
	for _, i := range m.attention() {
		if i.screen != screenFleet && (marks[i.screen] == "" || i.level == alarm) {
			marks[i.screen] = i.level.style().Render(i.mark())
		}
	}
	if m.live != nil && m.live.Running != nil && marks[screenCI] == "" {
		marks[screenCI] = styleAccent.Render("●")
	}
	var parts []string
	for i, name := range screenNames {
		label := fmt.Sprintf("%d %s", i+1, name)
		if i == m.screen {
			label = styleName.Render("[" + label + "]")
		} else {
			label = styleMuted.Render(label)
		}
		if marks[i] != "" {
			label += " " + marks[i]
		}
		parts = append(parts, label)
	}
	return " " + strings.Join(parts, "  ")
}

// screenTitle is the title of the box a full screen sits in.
func (m Model) screenTitle() string {
	switch m.screen {
	case screenCI:
		host, _, _ := strings.Cut(m.pcAddr, ":")
		if host == "" {
			return "CI"
		}
		return "CI · Punchcard on " + host
	case screenDeploys:
		return "Deploys · what runs, and what passed since"
	case screenSecurity:
		return "Security · the audits of what runs"
	}
	return ""
}

func (m Model) screenLines(w, h int) []string {
	switch m.screen {
	case screenCI:
		return m.ciScreen(w, h)
	case screenDeploys:
		return m.deploysScreen(w)
	case screenSecurity:
		return m.securityScreen(w, h)
	}
	return nil
}

func (m Model) noPunchcard() []string {
	switch {
	case m.askPC == nil:
		return []string{styleMuted.Render("No Punchcard in the fleet: give opcom one with \"punchcard\" in the fleet file.")}
	case m.pc == nil && m.pcErr != nil:
		return []string{styleWarn.Render("Punchcard didn't answer: " + m.pcErr.Error())}
	case m.pc == nil:
		return []string{styleMuted.Render("Asking Punchcard…")}
	}
	return nil
}

// ciItems is the CI screen's list: the build that runs, if any, then the
// finished ones, newest first.
func (m Model) ciItems() []opcom.Build {
	var out []opcom.Build
	if m.live != nil && m.live.Running != nil {
		out = append(out, *m.live.Running)
	}
	return append(out, m.ciBuilds()...)
}

func (m Model) selectedBuild() (opcom.Build, bool) {
	items := m.ciItems()
	if len(items) == 0 {
		return opcom.Build{}, false
	}
	return items[min(m.ciSel, len(items)-1)], true
}

// ciScreen is what Punchcard does: the queue, the builds (the running one
// first), and the selected build's log, which follows a running build.
func (m Model) ciScreen(w, h int) []string {
	if msg := m.noPunchcard(); msg != nil {
		return msg
	}
	var out []string
	switch {
	case m.live == nil || !m.live.Known:
		out = append(out, styleMuted.Render("This Punchcard doesn't say what it builds now (no /api/state)."))
	case len(m.live.Queue) > 0:
		for _, q := range m.live.Queue {
			out = append(out, styleMuted.Render("  waits  "+fitLeft(repoName(q.Repo), 14)+fitLeft(short(q.SHA), 9)+trigger(q)+" · "+elapsed(m.now().Sub(q.Queued))))
		}
	case m.live.Running == nil:
		out = append(out, styleMuted.Render("○ idle, nothing waits"))
	}

	items := m.ciItems()
	if len(items) == 0 {
		return append(out, "", styleMuted.Render("No builds yet."))
	}
	sel := min(m.ciSel, len(items)-1)
	var rows []string
	for i, b := range items {
		mark := " "
		if i == sel {
			mark = styleAccent.Render("▸")
		}
		res, took, at := styleOK.Render("✓"), "", when(b.Finished)
		switch {
		case b.Result == "":
			res, took, at = styleAccent.Render("▶"), elapsed(m.now().Sub(b.Started)), "building"
		case b.Result != "passed":
			res = styleBad.Render("✗")
		}
		if b.Result != "" && !b.Started.IsZero() {
			took = elapsed(b.Finished.Sub(b.Started))
		}
		rows = append(rows, mark+res+" "+styleText.Render(fitLeft(repoName(b.Repo), 14)+fitLeft(short(b.SHA), 9))+
			styleMuted.Render(fitLeft(trigger(b), 22)+fitLeft(at, 14)+took))
	}
	// The list takes a third of the screen at most; the log the rest.
	out = append(out, window(rows, sel, max(3, min(len(rows), h/3)))...)

	b := items[sel]
	line := b.Repo + " " + b.SHA + " · " + trigger(b)
	if b.Who != "" {
		line += " · by " + b.Who
	}
	var bins []string
	for name, sum := range b.Binaries {
		bins = append(bins, path.Base(name)+" "+short(sum))
	}
	slices.Sort(bins)
	if len(bins) > 0 {
		line += " · wrote " + strings.Join(bins, ", ")
	}
	out = append(out, "", styleName.Render("LOG ")+styleMuted.Render(line))
	return append(out, m.logLines(b, max(1, h-len(out)))...)
}

// logLines is the end of build b's log, n lines at most: the end is where
// a build fails, and where a running one is now.
func (m Model) logLines(b opcom.Build, n int) []string {
	switch {
	case m.askLog == nil:
		return nil
	case b.ID == "":
		return []string{styleMuted.Render("This build has no log.")}
	case b.ID != m.logID || (m.log == "" && m.logErr == nil):
		return []string{styleMuted.Render("Reading the log…")}
	case m.logErr != nil && m.log == "":
		return []string{styleWarn.Render(m.logErr.Error())}
	}
	var out []string
	for _, l := range strings.Split(strings.TrimRight(m.log, "\n"), "\n") {
		// Progress bars redraw a line with \r; what stays is the last draw.
		if i := strings.LastIndex(l, "\r"); i >= 0 {
			l = l[i+1:]
		}
		l = strings.ReplaceAll(ansi.Strip(l), "\t", "    ")
		style := styleText
		if strings.Contains(strings.ToLower(l), "fail") || strings.HasPrefix(l, "panic:") || strings.Contains(l, "error") {
			style = styleBad
		}
		out = append(out, style.Render(l))
	}
	if b.Result == "" {
		out = append(out, styleAccent.Render("█"))
	}
	return out[max(0, len(out)-n):]
}

// trigger says what started a build: "push main", "pr #4", "nightly".
func trigger(b opcom.Build) string {
	switch b.Event {
	case "push":
		return "push " + b.Branch
	case "pull_request":
		return fmt.Sprintf("pr #%d", b.PR)
	}
	return b.Event
}

// deploysScreen is every app on one table: what runs, the newest build
// that passed, and whether it's deployed.
func (m Model) deploysScreen(w int) []string {
	apps := m.apps()
	if len(apps) == 0 {
		return []string{styleMuted.Render("No apps from ipl on the machines that answered.")}
	}
	sec := m.sec()
	out := []string{styleHeading.Render(fitLeft("   APP", 16) + fitLeft("MACHINE", 13) + fitLeft("RUNS", 10) + fitLeft("NEWEST PASSED", 22) + "SINCE DEPLOY")}
	for i, r := range apps {
		a := r.app
		s := sec.of(a)
		mark := " "
		if i == m.deploySel {
			mark = styleAccent.Render("▸")
		}
		newest := styleMuted.Render(fitLeft("unknown", 22))
		switch {
		case s != nil && s.Behind != nil:
			newest = styleWarn.Render(fitLeft("⇡ "+short(s.Behind.SHA)+" "+ago(m.now().Sub(s.Behind.Finished)), 22))
		case s != nil && s.Audit != nil:
			newest = styleOK.Render(fitLeft("✓ this one", 22))
		}
		since := styleMuted.Render("–")
		if len(a.Deploys) > 0 {
			d := a.Deploys[0]
			since = resultText(d.Result) + styleMuted.Render(" "+when(d.Finished)+" by "+d.Who)
		}
		if !a.Running {
			since = styleWarn.Render("not running")
		}
		release := a.Release
		if release == "" {
			release = "?"
		}
		out = append(out, mark+appMark(a, s, m.now())+" "+styleText.Render(fitLeft(a.Name, 14))+styleMuted.Render(fitLeft(r.machine, 13))+
			styleText.Render(fitLeft(release, 10))+newest+since)
	}
	if a, ok := m.appAt(m.deploySel); ok {
		out = append(out, "")
		out = append(out, appScreen(a, m.pcView(), m.now())...)
	}
	return out
}

func (m Model) appAt(i int) (appRef, bool) {
	apps := m.apps()
	if i < len(apps) {
		return apps[i], true
	}
	return appRef{}, false
}

// securityScreen is every app's audit, the ones that need you first.
func (m Model) securityScreen(w, h int) []string {
	if msg := m.noPunchcard(); msg != nil {
		return msg
	}
	apps := m.apps()
	if len(apps) == 0 {
		return []string{styleMuted.Render("No apps from ipl on the machines that answered.")}
	}
	sec := m.sec()
	out := []string{styleHeading.Render(fitLeft("   APP", 16) + fitLeft("MACHINE", 13) + fitLeft("AUDITED", 14) + "FINDINGS")}
	for i, r := range apps {
		a := r.app
		s := sec.of(a)
		mark := " "
		if i == m.secSel {
			mark = styleAccent.Render("▸")
		}
		audited, findings := styleMuted.Render(fitLeft("not audited", 14)), styleMuted.Render("–")
		if s != nil && s.Audit != nil {
			audited = styleMuted.Render(fitLeft(ago(m.now().Sub(s.Audit.Checked)), 14))
			context := len(s.Audit.Findings) - len(s.Called)
			switch {
			case s.Audit.Error != "":
				findings = styleWarn.Render("audit failed")
			case len(s.Called) > 0:
				findings = styleBad.Render(fmt.Sprintf("✗ %d called", len(s.Called)))
				if s.Fix != nil {
					findings += styleMuted.Render(" · " + short(s.Fix.SHA) + " fixes")
				}
			default:
				findings = styleOK.Render("✓ none called")
			}
			if context > 0 {
				findings += styleMuted.Render(fmt.Sprintf(" · %d imported or required", context))
			}
		}
		out = append(out, mark+appMark(a, s, m.now())+" "+styleText.Render(fitLeft(a.Name, 14))+styleMuted.Render(fitLeft(r.machine, 13))+audited+findings)
	}
	if r, ok := m.appAt(m.secSel); ok {
		out = append(out, "")
		out = append(out, securityLines(r.app, sec.of(r.app), m.pcErr, m.now())...)
	}
	return out
}

// screenView is a full-width screen in one box, under the header and over
// the tabs.
func (m Model) screenView(w, body int) []string {
	lines := m.screenLines(w-4, body-2)
	for i, l := range lines {
		if ansi.StringWidth(l) > w-4 {
			lines[i] = ansi.Truncate(l, w-4, "…")
		}
	}
	return box(m.screenTitle(), lines, w, body, true)
}
