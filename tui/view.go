package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/vt100io/opcom"
	"github.com/vt100io/opcom/status"
)

const (
	leftWidth      = 30
	maxServiceRows = 8
	maxChangeRows  = 6
)

// window keeps n lines of a list, scrolled so line sel is among them.
func window(lines []string, sel, n int) []string {
	start := max(0, min(sel-n+1, len(lines)-n))
	return lines[start:min(len(lines), start+n)]
}

func (m Model) View() string {
	w, h := max(m.width, 60), max(m.height, 16)
	body := h - 2 // header and footer
	rows := make([]string, 0, h)
	rows = append(rows, m.header(w))
	if m.screen == screenFleet {
		left := m.left(body)
		right := box(m.rightTitle(), m.right(w-leftWidth-4, body-2), w-leftWidth, body, false)
		for i := range body {
			rows = append(rows, left[i]+right[i])
		}
	} else {
		rows = append(rows, m.screenView(w, body)...)
	}
	rows = append(rows, m.footer(w))
	return strings.Join(rows, "\n")
}

func (m Model) header(w int) string {
	s := styleBrand.Render(" opcom")
	switch {
	case !m.asked:
		s += styleMuted.Render(" · asking every machine…")
	case m.err != nil:
		s += styleBad.Render(" · " + m.err.Error())
	default:
		s += styleMuted.Render(fmt.Sprintf(" · asked %s · every %ds", ago(m.now().Sub(m.inv.AskedAt)), int(Every.Seconds())))
		if m.asking {
			s += styleAccent.Render(" · asking…")
		}
	}
	// What CI does, on every screen, at the right.
	if ci := m.ciLine(); ci != "" && m.screen != screenFleet {
		if gap := w - ansi.StringWidth(s) - ansi.StringWidth(ci) - 1; gap > 0 {
			s += strings.Repeat(" ", gap) + ci
		}
	}
	return fit(s, w)
}

func (m Model) footer(w int) string {
	keys := []struct{ k, what string }{
		{"↑↓", "select"}, {"r", "ask now"}, {"q", "quit"},
	}
	if m.screen == screenFleet {
		keys = append([]struct{ k, what string }{{"tab", "panel"}}, keys...)
	}
	var parts []string
	for _, k := range keys {
		parts = append(parts, styleAccent.Render(k.k)+" "+styleMuted.Render(k.what))
	}
	// The screens at the left, like tmux's windows; the keys at the right.
	tabs, help := m.tabs(), strings.Join(parts, "   ")+" "
	if gap := w - ansi.StringWidth(tabs) - ansi.StringWidth(help); gap > 0 {
		return tabs + strings.Repeat(" ", gap) + help
	}
	return fit(tabs, w)
}

// left stacks the four panels; Machines takes the height the others leave.
func (m Model) left(height int) []string {
	attn := m.attention()
	lines := []string{styleOK.Render("● all quiet")}
	switch {
	case !m.asked:
		lines = []string{styleMuted.Render("○ asking…")}
	case len(attn) > 0:
		lines = []string{attn.worst().style().Render(fmt.Sprintf("✗ %d need%s you", len(attn), plural(len(attn), "s", "")))}
	}
	n := len(m.inv.Machines)
	lines = append(lines, styleMuted.Render(fmt.Sprintf("%d %s · %d answered", n, plural(n, "machine", "machines"), answered(m.inv))))
	if ci := m.ciLine(); ci != "" {
		lines = append(lines, ci)
	}
	statusHeight := len(lines) + 2

	var services []string
	for i, a := range m.apps() {
		mark, name := " ", styleText.Render(fitLeft(a.app.Name, 11))
		if m.focus == panelServices && i == m.appSel {
			mark, name = styleAccent.Render("▸"), styleName.Render(fitLeft(a.app.Name, 11))
		}
		services = append(services, mark+appMark(a.app, m.sec().of(a.app), m.now())+" "+name+" "+styleMuted.Render(a.machine))
	}
	if len(services) == 0 {
		services = []string{styleMuted.Render("no apps from ipl yet")}
	}
	changes := m.changeLines(m.changes())

	// Services and Changes grow with what they list, up to a point;
	// Machines takes the rest.
	services = window(services, m.appSel, maxServiceRows)
	servicesHeight := min(max(len(services), 2), maxServiceRows) + 2
	changes = window(changes, m.changeSel, maxChangeRows)
	changesHeight := min(max(len(changes), 2), maxChangeRows) + 2
	fixed := statusHeight + servicesHeight + changesHeight
	var machines []string
	for i, mc := range m.inv.Machines {
		// The selection is a mark and a bold name, not a background: a
		// background is reset by every colored piece inside the row.
		mark, name := " ", styleText.Render(mc.Name)
		if m.focus == panelMachines && i == m.sel {
			mark, name = styleAccent.Render("▸"), styleName.Render(mc.Name)
		}
		line := mark + stateDot(mc) + " " + name
		if mc.Report != nil {
			line = fitLeft(line, 19) + styleMuted.Render("up "+upFor(mc.Report.Uptime))
		}
		machines = append(machines, line)
	}
	if len(machines) == 0 && m.asked {
		machines = []string{styleMuted.Render("no tagged machines")}
	}

	var out []string
	out = append(out, box("[1] Status", lines, leftWidth, statusHeight, m.focus == panelStatus)...)
	out = append(out, box("[2] Services", services, leftWidth, servicesHeight, m.focus == panelServices)...)
	out = append(out, box("[3] Machines", machines, leftWidth, height-fixed, m.focus == panelMachines)...)
	out = append(out, box("[4] Changes", changes, leftWidth, changesHeight, m.focus == panelChanges)...)
	return out
}

func (m Model) rightTitle() string {
	switch m.focus {
	case panelMachines:
		if mc, ok := m.selected(); ok {
			return mc.Name
		}
		return "Machines"
	case panelServices:
		if a, ok := m.selectedApp(); ok {
			return a.app.Name + " on " + a.machine
		}
		return "Services"
	case panelChanges:
		return "Changes"
	}
	return "Overview"
}

func (m Model) right(w, h int) []string {
	switch m.focus {
	case panelMachines:
		if mc, ok := m.selected(); ok {
			return m.machine(mc, w)
		}
	case panelServices:
		if a, ok := m.selectedApp(); ok {
			return appScreen(a, m.pcView(), m.now())
		}
		return []string{styleMuted.Render("No apps from ipl on the machines that answered.")}
	case panelChanges:
		return m.changesScreen(m.changes(), h)
	}
	return m.overview(w)
}

// overview is the first screen: quiet when nothing needs you.
func (m Model) overview(w int) []string {
	if !m.asked {
		return []string{styleMuted.Render("Asking every machine…")}
	}
	var out []string
	attn := m.attention()
	if len(attn) == 0 {
		out = append(out, styleOK.Render("Nothing needs you."))
	} else {
		out = append(out, styleName.Render(fmt.Sprintf("%d thing%s need%s you.", len(attn), plural(len(attn), "", "s"), plural(len(attn), "s", ""))))
		out = append(out, "")
		nameW := 2
		for _, a := range attn {
			nameW = max(nameW, min(15, ansi.StringWidth(a.machine)))
		}
		for _, a := range attn {
			// → 3 says which screen has the details (the tabs name it). The
			// text gives way to it, never the other way.
			hint := ""
			if a.screen != screenFleet {
				hint = fmt.Sprintf(" → %d", a.screen+1)
			}
			text := ansi.Truncate(a.text, max(10, w-nameW-3-ansi.StringWidth(hint)), "…")
			out = append(out, a.level.style().Render(a.mark())+" "+styleName.Render(fitLeft(a.machine, nameW))+" "+styleText.Render(text)+styleAccent.Render(hint))
		}
	}
	out = append(out, "")
	for _, mc := range m.inv.Machines {
		out = append(out, m.overviewRow(mc))
	}
	out = append(out, "", styleDim.Render("cpu and mem: sampled every 5s while you watch · disk: the fullest"))
	return out
}

func (m Model) overviewRow(mc opcom.Machine) string {
	name := styleText.Render(fitLeft(mc.Name, 15))
	if mc.Report == nil {
		return name + stateStyle(mc).Render(string(mc.State))
	}
	r := mc.Report
	h := m.hist[mc.Name]
	cpu, mem := []float64{}, []float64{}
	if h != nil {
		cpu, mem = h.cpu, h.mem
	}
	d := fullestDisk(r)
	return name +
		styleMuted.Render("cpu ") + spark(cpu, 8, cpuLevel(r.CPUPercent)) + pct(r.CPUPercent, cpuLevel(r.CPUPercent)) +
		styleMuted.Render("  mem ") + spark(mem, 8, memLevel(r.Memory.UsedPercent)) + pct(r.Memory.UsedPercent, memLevel(r.Memory.UsedPercent)) +
		styleMuted.Render("  disk ") + pct(d.UsedPercent, diskLevel(d.UsedPercent))
}

// machine is one machine's screen.
func (m Model) machine(mc opcom.Machine, w int) []string {
	var out []string
	tags := strings.Join(mc.Tags, " ")
	decl := "not declared"
	if len(mc.Declared) > 0 {
		decl = "declared by " + strings.Join(mc.Declared, ", ")
	}
	if mc.Report == nil {
		out = append(out,
			styleName.Render(mc.Name)+styleMuted.Render(" · "+tags),
			styleMuted.Render(decl),
			"",
			stateStyle(mc).Render(string(mc.State)),
		)
		if mc.Err != "" {
			out = append(out, styleText.Render(mc.Err))
		}
		if mc.State == opcom.NoResponder {
			out = append(out, "", styleDim.Render("Nothing answers on :"+status.Port+". Deploy unit-status there (cmd/unit-status in unit)."))
		}
		return out
	}
	r := mc.Report
	out = append(out,
		styleName.Render(mc.Name)+styleMuted.Render(fmt.Sprintf(" · %s · %s · %d CPUs · %s · up %s", tags, r.OS, r.CPUs, gib(r.Memory.TotalBytes), upFor(r.Uptime))),
		styleMuted.Render(decl+" · kernel "+r.Kernel),
	)
	if r.Reboot.Required {
		out = append(out, styleWarn.Render("waits for a reboot"+rebootFor(r.Reboot)))
	}
	out = append(out, "")
	h := m.hist[mc.Name]
	if h == nil {
		h = &history{}
	}
	graph := max(10, min(40, w-40))
	out = append(out,
		styleMuted.Render("cpu  ")+spark(h.cpu, graph, cpuLevel(r.CPUPercent))+pct(r.CPUPercent, cpuLevel(r.CPUPercent))+
			styleMuted.Render(fmt.Sprintf("   load %.2f %.2f %.2f", r.Load[0], r.Load[1], r.Load[2])),
		styleMuted.Render("mem  ")+spark(h.mem, graph, memLevel(r.Memory.UsedPercent))+pct(r.Memory.UsedPercent, memLevel(r.Memory.UsedPercent))+
			styleMuted.Render(fmt.Sprintf("   %s of %s", gib(r.Memory.TotalBytes-r.Memory.AvailableBytes), gib(r.Memory.TotalBytes))),
		"",
		styleHeading.Render("DISKS"),
	)
	for _, d := range r.Disks {
		out = append(out, styleText.Render(fitLeft(d.Mount, 12))+bar(d.UsedPercent, 20, diskLevel(d.UsedPercent))+pct(d.UsedPercent, diskLevel(d.UsedPercent))+
			styleMuted.Render(fmt.Sprintf("   %s free of %s", gib(d.FreeBytes), gib(d.TotalBytes))))
	}
	return append(out, appLines(r, m.sec(), m.now())...)
}

func (m Model) selected() (opcom.Machine, bool) {
	if m.sel < len(m.inv.Machines) {
		return m.inv.Machines[m.sel], true
	}
	return opcom.Machine{}, false
}

// attention is what needs you, worst first. Thresholds live in style.go.
type item struct {
	level   level
	machine string
	text    string
	screen  int // where the details are; screenFleet for the machine itself
}

type items []item

func (a items) worst() level {
	l := fine
	for _, i := range a {
		l = max(l, i.level)
	}
	return l
}

func (i item) mark() string {
	if i.level == alarm {
		return "✗"
	}
	return "!"
}

// attention is what m asks of you, Punchcard included.
func (m Model) attention() items {
	var extra []item
	if m.pcErr != nil {
		host, _, _ := strings.Cut(m.pcAddr, ":")
		extra = append(extra, item{notice, host, "Punchcard didn't answer: " + m.pcErr.Error(), screenCI})
	}
	if m.pc != nil {
		for _, b := range brokenBuilds(*m.pc) {
			extra = append(extra, item{alarm, "CI", fmt.Sprintf("build %s %s %s (%s)", repoName(b.Repo), short(b.SHA), b.Result, b.Event), screenCI})
		}
	}
	return attention(m.inv, m.sec(), m.now(), extra...)
}

func attention(inv opcom.Inventory, sec secFunc, now time.Time, extra ...item) items {
	out := items(extra)
	for _, mc := range inv.Machines {
		declared := len(mc.Declared) > 0
		switch mc.State {
		case opcom.Missing:
			out = append(out, item{alarm, mc.Name, "declared, but not in the tailnet", screenFleet})
		case opcom.Offline:
			out = append(out, item{alarm, mc.Name, "offline in the tailnet", screenFleet})
		case opcom.Silent:
			out = append(out, item{alarm, mc.Name, "silent: no answer in time", screenFleet})
		case opcom.Failing:
			out = append(out, item{alarm, mc.Name, "answers with an error: " + mc.Err, screenFleet})
		case opcom.NoResponder:
			if declared { // undeclared machines just haven't got one yet
				out = append(out, item{notice, mc.Name, "declared, but no responder on :" + status.Port, screenFleet})
			}
		}
		if r := mc.Report; r != nil {
			for _, d := range r.Disks {
				if l := diskLevel(d.UsedPercent); l > fine {
					out = append(out, item{l, mc.Name, fmt.Sprintf("disk %s %.0f%% full · %s left", d.Mount, d.UsedPercent, gib(d.FreeBytes)), screenFleet})
				}
			}
			if l := memLevel(r.Memory.UsedPercent); l > fine {
				out = append(out, item{l, mc.Name, fmt.Sprintf("memory %.0f%% used", r.Memory.UsedPercent), screenFleet})
			}
			for _, a := range r.Apps {
				if l, why, screen := appIssue(a, sec.of(a), now); l > fine {
					out = append(out, item{l, mc.Name, why, screen})
				}
			}
			if r.Reboot.Required {
				out = append(out, item{notice, mc.Name, "waits for a reboot" + rebootFor(r.Reboot), screenFleet})
			}
			// Only the newest run: an old failure that apt got past since
			// is history, and the timeline keeps it.
			if len(r.Packages) > 0 && r.Packages[0].Error != "" {
				out = append(out, item{alarm, mc.Name, "apt failed: " + r.Packages[0].Error, screenFleet})
			}
		}
	}
	// Worst first, otherwise in inventory order.
	var sorted items
	for _, l := range []level{alarm, notice} {
		for _, i := range out {
			if i.level == l {
				sorted = append(sorted, i)
			}
		}
	}
	return sorted
}

// box draws a panel with its title in the top border, like lazygit.
func box(title string, lines []string, width, height int, focus bool) []string {
	bs, ts := styleBorder, styleTitle
	if focus {
		bs, ts = styleBorderOn, styleTitleOn
	}
	inner := width - 2
	top := bs.Render("╭─ ") + ts.Render(title) + bs.Render(" "+strings.Repeat("─", max(0, inner-3-ansi.StringWidth(title)))+"╮")
	out := []string{top}
	for i := range height - 2 {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		out = append(out, bs.Render("│")+" "+fit(line, inner-1)+bs.Render("│"))
	}
	return append(out, bs.Render("╰"+strings.Repeat("─", inner)+"╯"))
}

// fit cuts or pads s to exactly w columns, counting what a terminal shows.
func fit(s string, w int) string {
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

func fitLeft(s string, w int) string { return fit(s, w) }

const ticks = "▁▂▃▄▅▆▇█"

// spark draws the last n samples, oldest left; samples not taken yet are dots.
func spark(vals []float64, n int, l level) string {
	if len(vals) > n {
		vals = vals[len(vals)-n:]
	}
	var b strings.Builder
	for _, v := range vals {
		i := int(v / 100 * float64(len([]rune(ticks))-1))
		i = max(0, min(i, len([]rune(ticks))-1))
		b.WriteRune([]rune(ticks)[i])
	}
	return styleDim.Render(strings.Repeat("·", n-len(vals))) + l.style().Render(b.String())
}

func bar(p float64, n int, l level) string {
	full := int(p/100*float64(n) + 0.5)
	full = max(0, min(full, n))
	return l.style().Render(strings.Repeat("█", full)) + styleDim.Render(strings.Repeat("░", n-full))
}

func pct(p float64, l level) string {
	s := fmt.Sprintf(" %3.0f%%", p)
	if l == fine {
		return styleText.Render(s)
	}
	return l.style().Render(s)
}

func stateDot(mc opcom.Machine) string { return stateStyle(mc).Render("●") }

func stateStyle(mc opcom.Machine) lipgloss.Style {
	switch mc.State {
	case opcom.Answered:
		return styleOK
	case opcom.NoResponder:
		if len(mc.Declared) == 0 {
			return styleDim
		}
		return styleWarn
	}
	return styleBad
}

func fullestDisk(r *status.Report) status.Disk {
	var d status.Disk
	for _, x := range r.Disks {
		if x.UsedPercent >= d.UsedPercent {
			d = x
		}
	}
	return d
}

func answered(inv opcom.Inventory) int {
	n := 0
	for _, m := range inv.Machines {
		if m.State == opcom.Answered {
			n++
		}
	}
	return n
}

func upFor(seconds float64) string {
	d := time.Duration(seconds) * time.Second
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

func gib(b uint64) string {
	g := float64(b) / (1 << 30)
	if g >= 10 {
		return fmt.Sprintf("%.0f GiB", g)
	}
	return fmt.Sprintf("%.1f GiB", g)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// rebootFor says what asked for the reboot. A new kernel is the usual
// reason, and Debian names every kernel installed since the last boot,
// removed ones too, so it says just that.
func rebootFor(r status.Reboot) string {
	var other []string
	kernel := false
	for _, p := range r.Packages {
		if strings.HasPrefix(p, "linux-image-") {
			kernel = true
		} else {
			other = append(other, p)
		}
	}
	if kernel {
		other = append([]string{"a new kernel"}, other...)
	}
	if len(other) == 0 {
		return ""
	}
	return " for " + strings.Join(other, ", ")
}

// ciLine is what Punchcard builds right now, for the Status panel: empty
// without a Punchcard, or one older than its live state.
func (m Model) ciLine() string {
	switch {
	case m.askLive == nil:
		return ""
	case m.liveErr != nil:
		return styleWarn.Render("! CI: no answer")
	case m.live == nil || !m.live.Known:
		return ""
	}
	q := ""
	if n := len(m.live.Queue); n > 0 {
		q = styleMuted.Render(fmt.Sprintf(" +%d", n)) // queued: the panel is narrow
	}
	if r := m.live.Running; r != nil {
		return styleAccent.Render("▶ ") + styleText.Render(repoName(r.Repo)+" "+short(r.SHA)) +
			styleMuted.Render(" "+elapsed(m.now().Sub(r.Started))) + q
	}
	return styleMuted.Render("○ CI idle") + q
}

// repoName drops the owner: the fleet's repos mostly share one.
func repoName(repo string) string {
	if _, name, ok := strings.Cut(repo, "/"); ok {
		return name
	}
	return repo
}
