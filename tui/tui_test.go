package tui

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/vt100io/opcom"
	"github.com/vt100io/opcom/status"
)

var t0 = time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)

// The screens show local time; the tests read the same anywhere.
func TestMain(m *testing.M) {
	time.Local = time.UTC
	os.Exit(m.Run())
}

func healthy(name string, cpu, mem, disk float64) opcom.Machine {
	return opcom.Machine{Name: name, Tags: []string{"tag:" + name}, Declared: []string{`Host("` + name + `")`}, State: opcom.Answered,
		Report: &status.Report{Version: 1, OS: "Debian GNU/Linux 13 (trixie)", Kernel: "6.12", CPUs: 4, Uptime: 8 * 86400,
			CPUPercent: cpu, Load: [3]float64{0.04, 0.02, 0},
			Memory: status.Memory{TotalBytes: 8 << 30, AvailableBytes: 7 << 30, UsedPercent: mem},
			Disks:  []status.Disk{{Mount: "/", FS: "ext4", TotalBytes: 80 << 30, FreeBytes: 75 << 30, UsedPercent: disk}}}}
}

func model(inv opcom.Inventory) Model {
	m := New(func(context.Context) (opcom.Inventory, error) { return inv, nil })
	m.now = func() time.Time { return t0.Add(3 * time.Second) }
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	next, _ = next.Update(inventoryMsg{inv: inv})
	return next.(Model)
}

func lines(v string) []string { return strings.Split(v, "\n") }

// The view fills the window exactly: no line wider, no line more.
func checkFits(t *testing.T, m Model) {
	t.Helper()
	ls := lines(m.View())
	if len(ls) != m.height {
		t.Errorf("%d lines, window is %d", len(ls), m.height)
	}
	for i, l := range ls {
		if w := ansi.StringWidth(l); w != m.width {
			t.Errorf("line %d is %d wide, window is %d: %q", i, w, m.width, ansi.Strip(l))
		}
	}
}

func TestQuietWhenNothingNeedsYou(t *testing.T) {
	m := model(opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{healthy("vt100", 2, 7, 6)}})
	checkFits(t, m)
	v := ansi.Strip(m.View())
	for _, s := range []string{"Nothing needs you.", "● all quiet", "asked 3s ago", "vt100", "1 machine · 1 answered"} {
		if !strings.Contains(v, s) {
			t.Errorf("view lacks %q:\n%s", s, v)
		}
	}
}

func TestSaysWhatNeedsYou(t *testing.T) {
	inv := opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{
		healthy("vt100", 2, 7, 6),
		healthy("dwh", 30, 60, 94),
		{Name: "gone", Declared: []string{`Host("gone")`}, State: opcom.Missing},
		{Name: "web-3", Tags: []string{"tag:web"}, State: opcom.NoResponder}, // undeclared: not a problem yet
	}}
	m := model(inv)
	checkFits(t, m)
	v := ansi.Strip(m.View())
	for _, s := range []string{"2 things need you.", "✗ 2 need you", "disk / 94% full", "declared, but not in the tailnet"} {
		if !strings.Contains(v, s) {
			t.Errorf("view lacks %q:\n%s", s, v)
		}
	}
	if strings.Contains(v, "web-3          declared") {
		t.Error("an undeclared machine without a responder is listed as needing you")
	}
	// Worst first.
	a := attention(inv, nil, t0)
	if len(a) != 2 || a[0].level != alarm {
		t.Errorf("attention %+v", a)
	}
}

func TestMachineScreen(t *testing.T) {
	m := model(opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{healthy("a", 1, 1, 1), healthy("vt100", 2, 7, 6)}})
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(Model)
	if m.focus != panelMachines || m.sel != 1 {
		t.Fatalf("focus %d sel %d", m.focus, m.sel)
	}
	checkFits(t, m)
	v := ansi.Strip(m.View())
	for _, s := range []string{"─ vt100 ─", "▸● vt100", `declared by Host("vt100")`, "load 0.04", "DISKS", "75 GiB free of 80 GiB"} {
		if !strings.Contains(v, s) {
			t.Errorf("machine screen lacks %q:\n%s", s, v)
		}
	}
	// Selection stops at the last machine.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if next.(Model).sel != 1 {
		t.Error("selection ran past the last machine")
	}
}

// Graphs show what happened while you watched: one sample per answer.
func TestHistoryGrows(t *testing.T) {
	m := model(opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{healthy("vt100", 2, 7, 6)}})
	for i := range keep + 5 {
		next, _ := m.Update(inventoryMsg{inv: opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{healthy("vt100", float64(i), 7, 6)}}})
		m = next.(Model)
	}
	if h := m.hist["vt100"]; len(h.cpu) != keep || h.cpu[keep-1] != keep+4 {
		t.Errorf("history %d samples, last %v", len(h.cpu), h.cpu[len(h.cpu)-1])
	}
}

func TestSmallAndEmptyWindows(t *testing.T) {
	m := New(func(context.Context) (opcom.Inventory, error) { return opcom.Inventory{}, nil })
	m.now = func() time.Time { return t0 }
	next, _ := m.Update(tea.WindowSizeMsg{Width: 60, Height: 16})
	checkFits(t, next.(Model)) // before the first answer
	if v := ansi.Strip(next.(Model).View()); !strings.Contains(v, "asking") {
		t.Errorf("first view doesn't say it's asking:\n%s", v)
	}
}

func TestSpark(t *testing.T) {
	if got := ansi.Strip(spark([]float64{0, 50, 100}, 5, fine)); got != "··▁▄█" {
		t.Errorf("spark %q", got)
	}
}

func withApps(mc opcom.Machine, apps ...status.App) opcom.Machine {
	mc.Report.Apps = apps
	return mc
}

func app(name string, running bool, result string) status.App {
	at := t0.Add(-2 * time.Hour)
	return status.App{Name: name, Release: "9463b1f", Running: running, MemoryBytes: 12 << 20, MemoryMaxBytes: 128 << 20, Tasks: 7,
		Port: 8080, Domains: []string{name + ".io"},
		Deploys: []status.Deploy{
			{Version: "9463b1f", Previous: "4e30d97", CI: "success", SameAsCI: true, Who: "stianh@github", From: "elcap", Started: at.Add(-3 * time.Second), Finished: at, Result: result},
			{Version: "4e30d97", CI: "skipped", Who: "stianh@github", Started: at.Add(-48 * time.Hour), Finished: at.Add(-48 * time.Hour), Result: "live"},
		}}
}

func TestServices(t *testing.T) {
	inv := opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{
		withApps(healthy("vt100", 2, 7, 6), app("vt100", true, "live"), app("punchcard", true, "live")),
	}}
	m := model(inv)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Nothing needs you.") {
		t.Errorf("healthy apps need you:\n%s", v)
	}
	next := focus(m, panelServices)
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyDown}) // punchcard, then vt100: by name
	m = next.(Model)
	if m.focus != panelServices || m.appSel != 1 {
		t.Fatalf("focus %d appSel %d", m.focus, m.appSel)
	}
	checkFits(t, m)
	v := ansi.Strip(m.View())
	for _, s := range []string{
		"─ vt100 on vt100 ─", "▸✓ vt100", "release 9463b1f", "vt100.io · :8080 · memory 12 MiB of 128 MiB · 7 tasks",
		"LATEST DEPLOY", "9463b1f live · CI ✓ · same as CI · before 4e30d97", "by stianh@github from elcap · took 3s",
		"HISTORY", "CI skipped", "ipl logs",
	} {
		if !strings.Contains(v, s) {
			t.Errorf("app screen lacks %q:\n%s", s, v)
		}
	}
}

func TestAppsThatNeedYou(t *testing.T) {
	inv := opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{
		withApps(healthy("vt100", 2, 7, 6), app("vt100", true, "rolled-back"), app("splash", false, "live")),
	}}
	a := attention(inv, nil, t0)
	if len(a) != 2 || a[0].level != alarm || a[1].level != notice {
		t.Fatalf("attention %+v", a)
	}
	v := ansi.Strip(model(inv).View())
	for _, s := range []string{"app vt100: 9463b1f rolled back to 4e30d97", "app splash is not running"} {
		if !strings.Contains(v, s) {
			t.Errorf("overview lacks %q:\n%s", s, v)
		}
	}
	// The machine screen lists its apps too.
	m := model(inv)
	next := focus(m, panelMachines)
	if v := ansi.Strip(next.(Model).View()); !strings.Contains(v, "APPS from ipl") || !strings.Contains(v, "rolled-back") {
		t.Errorf("machine screen lacks its apps:\n%s", v)
	}
}

func TestAgo(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Second: "just now", 21 * time.Second: "21s ago", 5 * time.Minute: "5m ago",
		5807 * time.Minute: "4d ago", 3 * time.Hour: "3h ago", 47 * time.Hour: "47h ago",
	} {
		if got := ago(d); got != want {
			t.Errorf("ago(%v) = %q, want %q", d, got, want)
		}
	}
}

func withPackages(mc opcom.Machine, reboot bool, runs ...status.PackageRun) opcom.Machine {
	mc.Report.Packages = runs
	if reboot {
		mc.Report.Reboot = status.Reboot{Required: true, Packages: []string{"linux-image-6.12.118"}}
	}
	return mc
}

// Night upgrades come as a dozen apt runs a minute apart: one change.
func nightly(at time.Time) []status.PackageRun {
	u := "/usr/bin/unattended-upgrade"
	return []status.PackageRun{ // newest first, as the responder sends them
		{Started: at.Add(11 * time.Second), Command: u, Removed: []status.Package{{Name: "linux-image-6.12.117", From: "6.12.117-1"}}},
		{Started: at.Add(time.Second), Command: u,
			Installed: []status.Package{{Name: "linux-image-6.12.118", To: "6.12.118-1"}},
			Upgraded:  []status.Package{{Name: "linux-image-cloud-amd64", From: "6.12.117-1", To: "6.12.118-1"}}},
		{Started: at, Command: u, Upgraded: []status.Package{{Name: "libk5crypto3", From: "1.21.3-5+deb13u1", To: "1.21.3-5+deb13u2"}}},
	}
}

func TestChanges(t *testing.T) {
	jq := status.PackageRun{Started: t0.Add(-3 * 24 * time.Hour), Command: "apt install jq", RequestedBy: "stianh",
		Installed: []status.Package{{Name: "jq", To: "1.7.1-6"}}}
	inv := opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{
		withPackages(withApps(healthy("vt100", 2, 7, 6), app("vt100", true, "live")), false, append(nightly(t0.Add(-3*time.Hour)), jq)...),
	}}
	cs := changesOf(inv, nil, "")
	// The nightly runs, the deploy 2h ago and the one 2 days before, jq.
	if len(cs) != 4 {
		for _, c := range cs {
			t.Log(c.at, c.short)
		}
		t.Fatalf("%d changes", len(cs))
	}
	if cs[0].short != "deploy vt100" || cs[1].short != "4 packages" || cs[3].short != "1 package" {
		t.Errorf("order: %q %q %q", cs[0].short, cs[1].short, cs[3].short)
	}

	m := model(inv)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Nothing needs you.") || !strings.Contains(v, "3h ago   4 packages") {
		t.Errorf("changes ask for attention, or aren't listed:\n%s", v)
	}
	next := focus(m, panelChanges)
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(Model)
	if m.focus != panelChanges || m.changeSel != 1 {
		t.Fatalf("focus %d changeSel %d", m.focus, m.changeSel)
	}
	checkFits(t, m)
	v := ansi.Strip(m.View())
	for _, s := range []string{
		"TODAY", "deploy vt100 9463b1f live · CI ✓",
		"packages 2 upgraded · 1 installed · 1 removed", "by unattended-upgrade",
		"↑ linux-image-cloud-amd64 6.12.117-1 → 6.12.118-1", "+ linux-image-6.12.118 6.12.118-1", "− linux-image-6.12.117 6.12.117-1",
		"packages 1 installed · apt install jq by stianh",
	} {
		if !strings.Contains(v, s) {
			t.Errorf("timeline lacks %q:\n%s", s, v)
		}
	}
	if strings.Contains(v, "by stianh@github from elcap") {
		t.Error("an unselected change is opened")
	}
}

// The timeline scrolls so the selected change stays in view.
func TestChangesScroll(t *testing.T) {
	var runs []status.PackageRun
	for i := range 30 {
		runs = append(runs, status.PackageRun{Started: t0.Add(-time.Duration(i) * time.Hour), Command: "apt install x" + string(rune('a'+i)),
			Installed: []status.Package{{Name: "x", To: "1"}}})
	}
	m := model(opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{withPackages(healthy("vt100", 2, 7, 6), false, runs...)}})
	next := focus(m, panelChanges)
	for range 29 {
		next, _ = next.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	m = next.(Model)
	checkFits(t, m)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "▸· 04:00 packages 1 installed · apt install x~") || !strings.Contains(v, "▸29h ago  1 package") {
		t.Errorf("the last change is out of view:\n%s", v)
	}
}

func TestRebootAndFailedApt(t *testing.T) {
	runs := nightly(t0.Add(-time.Hour))
	runs[0].Error = "Sub-process /usr/bin/dpkg returned an error code (1)"
	inv := opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{withPackages(healthy("vt100", 2, 7, 6), true, runs...)}}
	a := attention(inv, nil, t0)
	if len(a) != 2 || a[0].level != alarm || a[1].level != notice {
		t.Fatalf("attention %+v", a)
	}
	v := ansi.Strip(model(inv).View())
	for _, s := range []string{"apt failed: Sub-process", "waits for a reboot for a new kernel"} {
		if !strings.Contains(v, s) {
			t.Errorf("overview lacks %q:\n%s", s, v)
		}
	}
	// A failure apt got past since is history, not a problem.
	runs = append([]status.PackageRun{{Started: t0, Command: "apt upgrade", Upgraded: []status.Package{{Name: "a", From: "1", To: "2"}}}}, runs...)
	if a := attention(opcom.Inventory{Machines: []opcom.Machine{withPackages(healthy("vt100", 2, 7, 6), false, runs...)}}, nil, t0); len(a) != 0 {
		t.Errorf("an old apt failure needs you: %+v", a)
	}
}

func TestCommand(t *testing.T) {
	for in, want := range map[string]string{"/usr/bin/unattended-upgrade": "unattended-upgrade", "apt install jq": "apt install jq", "": "apt"} {
		if got := command(in); got != want {
			t.Errorf("command(%q) = %q", in, got)
		}
	}
}

func TestRebootFor(t *testing.T) {
	for _, c := range []struct {
		pkgs []string
		want string
	}{
		{nil, ""},
		{[]string{"linux-image-6.12.117+deb13-cloud-amd64", "linux-image-6.12.118+deb13-cloud-amd64"}, " for a new kernel"},
		{[]string{"libc6", "linux-image-6.12.118"}, " for a new kernel, libc6"},
		{[]string{"dbus"}, " for dbus"},
	} {
		if got := rebootFor(status.Reboot{Required: true, Packages: c.pkgs}); got != c.want {
			t.Errorf("rebootFor(%q) = %q, want %q", c.pkgs, got, c.want)
		}
	}
}

// pcFleet: vt100 runs 9463b1f, whose audit has a vulnerability its code
// reaches. fixed is the commit of a later build without it, or "" for none.
func pcFleet(fixed string) (opcom.Inventory, opcom.Punchcard) {
	a := app("vt100", true, "live")
	a.Deploys[0].SHA256 = "sum-9463b1f"
	inv := opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{withApps(healthy("vt100", 2, 7, 6), a, app("punchcard", true, "live"))}}
	called := opcom.Finding{ID: "GO-2026-4441", Ecosystem: "Go", Package: "golang.org/x/net", Version: "v0.17.0", Fixed: "v0.45.0", Reach: "called",
		Summary: "Infinite parsing loop in golang.org/x/net"}
	required := opcom.Finding{ID: "GO-2024-2687", Ecosystem: "Go", Package: "golang.org/x/net", Version: "v0.17.0", Fixed: "v0.23.0", Reach: "required"}
	pc := opcom.Punchcard{
		Builds: []opcom.Build{{Repo: "vt100io/vt100", SHA: "9463b1f00", Event: "push", Result: "passed", Finished: t0.Add(-48 * time.Hour)}},
		Audits: []opcom.Audit{{Repo: "vt100io/vt100", SHA: "9463b1f00", Artifact: "bin/vt100", SHA256: "sum-9463b1f", Scanner: "govulncheck v1.10.0",
			Checked: t0.Add(-2 * time.Hour), Findings: []opcom.Finding{called, required}}},
	}
	if fixed != "" {
		pc.Builds = append([]opcom.Build{{Repo: "vt100io/vt100", SHA: fixed, Event: "push", Result: "passed", Finished: t0.Add(-time.Hour)}}, pc.Builds...)
		pc.Audits = append([]opcom.Audit{{Repo: "vt100io/vt100", SHA: fixed, Artifact: "bin/vt100", SHA256: "sum-fix", Checked: t0.Add(-time.Hour), Findings: []opcom.Finding{required}}}, pc.Audits...)
	}
	return inv, pc
}

func withPC(t *testing.T, inv opcom.Inventory, pc opcom.Punchcard, err error) Model {
	t.Helper()
	m := New(func(context.Context) (opcom.Inventory, error) { return inv, nil }).
		WithPunchcard("vt100:8081", func(context.Context) (opcom.Punchcard, error) { return pc, err })
	m.now = func() time.Time { return t0.Add(3 * time.Second) }
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	next, _ = next.Update(inventoryMsg{inv: inv})
	next, _ = next.Update(punchcardMsg{pc, err})
	return next.(Model)
}

func appView(t *testing.T, m Model, sel int) string {
	t.Helper()
	next := focus(m, panelServices)
	for range sel {
		next, _ = next.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	checkFits(t, next.(Model))
	return ansi.Strip(next.(Model).View())
}

// The win: a fix that passed CI and isn't deployed.
func TestFixReadyNotDeployed(t *testing.T) {
	inv, pc := pcFleet("a1b2c3d4")
	m := withPC(t, inv, pc, nil)
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "app vt100 reaches GO-2026-4441; a1b2c3d fixes it") {
		t.Errorf("overview:\n%s", v)
	}
	v = appView(t, m, 1) // punchcard, then vt100
	for _, s := range []string{
		"SECURITY from Punchcard", "audited 2h ago · govulncheck v1.10.0 · bin/vt100 9463b1f",
		"✗ GO-2026-4441", "golang.org/x/net v0.17.0 → v0.45.0", "Infinite parsing loop",
		"a1b2c3d fixes it: passed CI, audited without it → ipl deploy",
		"1 more known in what it includes, not reached by its code.",
	} {
		if !strings.Contains(v, s) {
			t.Errorf("app screen lacks %q:\n%s", s, v)
		}
	}
}

func TestNoFixYetSaysWhatToBump(t *testing.T) {
	inv, pc := pcFleet("")
	v := ansi.Strip(withPC(t, inv, pc, nil).View())
	if !strings.Contains(v, "app vt100 reaches GO-2026-4441, not fixed yet") {
		t.Errorf("overview:\n%s", v)
	}
	if v := appView(t, withPC(t, inv, pc, nil), 1); !strings.Contains(v, "No build without them yet: bump golang.org/x/net to v0.45.0.") {
		t.Errorf("app screen:\n%s", v)
	}
}

// Required-only findings, and apps Punchcard never audited, are quiet.
func TestSecurityQuiet(t *testing.T) {
	inv, pc := pcFleet("")
	pc.Audits[0].Findings = pc.Audits[0].Findings[1:] // only the required one
	m := withPC(t, inv, pc, nil)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Nothing needs you.") {
		t.Errorf("not quiet:\n%s", v)
	}
	if v := appView(t, m, 1); !strings.Contains(v, "Nothing known that the code reaches.") {
		t.Errorf("vt100:\n%s", v)
	}
	if v := appView(t, m, 0); !strings.Contains(v, "Not audited: Punchcard has no audit of this binary.") {
		t.Errorf("punchcard:\n%s", v)
	}
}

func TestStaleAndFailedAudits(t *testing.T) {
	inv, pc := pcFleet("")
	pc.Audits[0].Findings = nil
	pc.Audits[0].Checked = t0.Add(-5 * 24 * time.Hour)
	if a := withPC(t, inv, pc, nil).attention(); len(a) != 1 || a[0].level != notice || a[0].text != "app vt100: audited 5d ago" {
		t.Errorf("stale: %+v", a)
	}
	pc.Audits[0].Checked, pc.Audits[0].Error = t0, "no network"
	if a := withPC(t, inv, pc, nil).attention(); len(a) != 1 || a[0].text != "app vt100: its last audit failed" {
		t.Errorf("failed: %+v", a)
	}
}

// Punchcard down is a notice; its last answer is kept.
func TestPunchcardDown(t *testing.T) {
	inv, pc := pcFleet("a1b2c3d4")
	m := withPC(t, inv, pc, nil)
	next, _ := m.Update(punchcardMsg{err: errors.New("connection refused")})
	m = next.(Model)
	a := m.attention()
	texts := []string{}
	for _, i := range a {
		texts = append(texts, i.text)
	}
	if len(a) != 2 || !strings.Contains(strings.Join(texts, "|"), "Punchcard didn't answer: connection refused") || !strings.Contains(strings.Join(texts, "|"), "fixes it") {
		t.Errorf("%q", texts)
	}
}

// Without a Punchcard in the fleet, there's no SECURITY section at all.
func TestNoPunchcard(t *testing.T) {
	inv, _ := pcFleet("")
	if v := appView(t, model(inv), 1); strings.Contains(v, "SECURITY") {
		t.Errorf("security without Punchcard:\n%s", v)
	}
}

// What Punchcard builds right now sits in the Status panel, and goes when
// Punchcard is older than its live state.
func TestCILine(t *testing.T) {
	inv := opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{healthy("vt100", 2, 7, 6)}}
	live := func(l opcom.Live) string {
		m := model(inv).WithPunchcardLive(func(context.Context) (opcom.Live, error) { return l, nil })
		next, _ := m.Update(liveMsg{live: l})
		checkFits(t, next.(Model))
		return ansi.Strip(next.(Model).View())
	}
	v := live(opcom.Live{Known: true, Running: &opcom.Build{Repo: "vt100io/unit", SHA: "u1234567890", Started: t0.Add(-72 * time.Second)},
		Queue: []opcom.Build{{Repo: "vt100io/vakt"}, {Repo: "vt100io/smed"}}})
	if !strings.Contains(v, "▶ unit u123456 1m15s +2") {
		t.Errorf("running:\n%s", v)
	}
	if v := live(opcom.Live{Known: true}); !strings.Contains(v, "○ CI idle") {
		t.Errorf("idle:\n%s", v)
	}
	if v := live(opcom.Live{}); strings.Contains(v, "CI idle") || strings.Contains(v, "▶") || strings.Contains(v, "CI: no answer") {
		t.Errorf("old Punchcard shows a CI line:\n%s", v)
	}
}

// A newer passed build of what runs, not deployed: a notice, and the app
// says which.
func TestBehindIsANotice(t *testing.T) {
	a := status.App{Name: "vt100", Release: "a111111", Running: true,
		Deploys: []status.Deploy{{Version: "a111111", SHA256: "sum-old", Result: "live", Finished: t0.Add(-5 * time.Hour)}}}
	inv := opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{withApps(healthy("vt100", 2, 7, 6), a)}}
	pc := opcom.Punchcard{Builds: []opcom.Build{
		{Repo: "vt100io/vt100", SHA: "b2222222", Event: "push", Result: "passed", Finished: t0.Add(-2 * time.Hour), Binaries: map[string]string{"bin/vt100": "sum-new"}},
		{Repo: "vt100io/vt100", SHA: "a1111111", Event: "push", Result: "passed", Finished: t0.Add(-6 * time.Hour), Binaries: map[string]string{"bin/vt100": "sum-old"}},
	}}
	m := withPC(t, inv, pc, nil)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "app vt100: b222222 passed 2h ago, not deployed") {
		t.Errorf("overview:\n%s", v)
	}
	if v := appView(t, m, 0); !strings.Contains(v, "⇡ b222222 passed 2h ago, not deployed · ipl deploy in vt100") {
		t.Errorf("app:\n%s", v)
	}
}

// Builds join the timeline; a nightly rebuild that passes doesn't, one
// that fails does.
func TestBuildsInTimeline(t *testing.T) {
	pc := opcom.Punchcard{Builds: []opcom.Build{
		{Repo: "vt100io/smed", SHA: "s1", Event: "nightly", Result: "failed", Started: t0.Add(-5 * time.Hour), Finished: t0.Add(-5*time.Hour + time.Minute)},
		{Repo: "vt100io/unit", SHA: "u1", Event: "nightly", Result: "passed", Finished: t0.Add(-5 * time.Hour)},
		{Repo: "vt100io/vakt", SHA: "v1234567", Event: "push", Branch: "main", Who: "stianh", Result: "passed",
			Started: t0.Add(-time.Hour - 42*time.Second), Finished: t0.Add(-time.Hour), Binaries: map[string]string{"bin/vakt": "x"}},
		{Repo: "vt100io/vakt", SHA: "v0", Result: "dropped"},
	}}
	cs := changesOf(opcom.Inventory{}, &pc, "vt100")
	if len(cs) != 2 || cs[0].short != "build vakt" || cs[1].short != "build smed" || cs[1].level != alarm || cs[0].level != fine {
		for _, c := range cs {
			t.Log(c.at, c.short, c.level)
		}
		t.Fatalf("%d changes", len(cs))
	}
	d := ansi.Strip(strings.Join(cs[0].detail, "\n"))
	if !strings.Contains(d, "vt100io/vakt · push main · by stianh · took 42s") || !strings.Contains(d, "wrote vakt") {
		t.Errorf("detail: %s", d)
	}
}

// focus moves the fleet screen's focus to panel with tab, from Status.
func focus(m tea.Model, panel int) tea.Model {
	for range panel {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	}
	return m
}

// screensFleet: vt100 runs an app with a newer passed build waiting, and
// smed's last build of main failed.
func screensFleet(t *testing.T) Model {
	t.Helper()
	a := status.App{Name: "vt100", Release: "a111111", Running: true,
		Deploys: []status.Deploy{{Version: "a111111", SHA256: "sum-old", Result: "live", Who: "stianh", Finished: t0.Add(-5 * time.Hour)}}}
	inv := opcom.Inventory{AskedAt: t0, Machines: []opcom.Machine{withApps(healthy("vt100", 2, 7, 6), a), healthy("halfdome", 1, 2, 12)}}
	pc := opcom.Punchcard{Builds: []opcom.Build{
		{ID: "id3", Repo: "vt100io/smed", SHA: "s9999999", Event: "push", Branch: "main", Result: "failed", Started: t0.Add(-31 * time.Minute), Finished: t0.Add(-30 * time.Minute)},
		{ID: "id2", Repo: "vt100io/vt100", SHA: "b2222222", Event: "push", Branch: "main", Who: "stianh", Result: "passed",
			Started: t0.Add(-2*time.Hour - 40*time.Second), Finished: t0.Add(-2 * time.Hour), Binaries: map[string]string{"bin/vt100": "sum-new"}},
		{ID: "id1", Repo: "vt100io/vt100", SHA: "a1111111", Event: "push", Branch: "main", Result: "passed", Finished: t0.Add(-6 * time.Hour), Binaries: map[string]string{"bin/vt100": "sum-old"}},
	}}
	m := withPC(t, inv, pc, nil).WithPunchcardLive(func(context.Context) (opcom.Live, error) { return opcom.Live{}, nil })
	next, _ := m.Update(liveMsg{live: opcom.Live{Known: true, Running: &opcom.Build{ID: "run1", Repo: "vt100io/unit", SHA: "u1234567", Event: "push", Branch: "main", Started: t0.Add(-time.Minute)},
		Queue: []opcom.Build{{Repo: "vt100io/vakt", SHA: "v7654321", Event: "push", Branch: "main", Queued: t0.Add(-20 * time.Second)}}}})
	return next.(Model)
}

func screen(t *testing.T, m Model, key string) string {
	t.Helper()
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	checkFits(t, next.(Model))
	return ansi.Strip(next.(Model).View())
}

// The first screen still sums up everything that needs you, and says
// where the details are; the tabs mark the screens that need you.
func TestFleetSumsUpEveryScreen(t *testing.T) {
	m := screensFleet(t)
	v := screen(t, m, "1")
	for _, s := range []string{
		"CI    build smed s999999 failed (push) → 2",
		"app vt100: b222222 passed 2h ago, not deployed → 3",
		"[1 Fleet]", "2 CI ✗", "3 Deploys !", "4 Security",
	} {
		if !strings.Contains(v, s) {
			t.Errorf("fleet lacks %q:\n%s", s, v)
		}
	}
}

func TestCIScreen(t *testing.T) {
	v := screen(t, screensFleet(t), "2")
	for _, s := range []string{
		"[2 CI]", "CI · Punchcard on vt100",
		"waits  vakt          v765432  push main · 23s",
		"▸▶ unit          u123456  push main             building      1m03s", // the running build, selected first
		"✗ smed          s999999  push main", "✓ vt100         b222222  push main",
		"LOG vt100io/unit u1234567 · push main",
	} {
		if !strings.Contains(v, s) {
			t.Errorf("CI screen lacks %q:\n%s", s, v)
		}
	}
}

// The selected build's log: the end of it, and it follows a running build.
func TestCILog(t *testing.T) {
	asked := map[string]int{}
	m := screensFleet(t).WithPunchcardLog(func(_ context.Context, id string) (string, error) {
		asked[id]++
		return "", nil
	})
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	if cmd == nil {
		t.Fatal("opening CI doesn't read the running build's log")
	}
	m = next.(Model)
	if m.logID != "run1" {
		t.Fatalf("reads the log of %q, want the running build run1", m.logID)
	}
	next, _ = m.Update(logMsg{"run1", "$ mise run ci\n[test] ok  github.com/vt100io/unit\n\x1b[32mgreen\x1b[0m\rdone\n", nil})
	m = next.(Model)
	checkFits(t, m)
	v := ansi.Strip(m.View())
	for _, s := range []string{"$ mise run ci", "[test] ok  github.com/vt100io/unit", "done", "█"} {
		if !strings.Contains(v, s) {
			t.Errorf("running log lacks %q:\n%s", s, v)
		}
	}
	if strings.Contains(v, "green") {
		t.Errorf("a redrawn line shows its first draw:\n%s", v)
	}
	// It reads the running log again after LogEvery, not before.
	if m.logCmd() != nil {
		t.Error("reads again at once")
	}
	m.now = func() time.Time { return t0.Add(3*time.Second + LogEvery) }
	if m.logCmd() == nil {
		t.Error("doesn't follow the running build")
	}

	// Down to smed's failed build: its log, read once.
	m.logAsking = false
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(Model)
	if m.logID != "id3" {
		t.Fatalf("reads the log of %q, want id3", m.logID)
	}
	next, _ = m.Update(logMsg{"id3", "--- FAIL: TestPlan (0.01s)\nFAIL\n", nil})
	m = next.(Model)
	v = ansi.Strip(m.View())
	if !strings.Contains(v, "LOG vt100io/smed s9999999 · push main") || !strings.Contains(v, "--- FAIL: TestPlan") || strings.Contains(v, "█") {
		t.Errorf("failed build's log:\n%s", v)
	}
	if m.logCmd() != nil {
		t.Error("reads a finished build's log again")
	}
}

func TestDeploysScreen(t *testing.T) {
	v := screen(t, screensFleet(t), "3")
	for _, s := range []string{"[3 Deploys]", "APP", "NEWEST PASSED", "vt100", "a111111", "⇡ b222222 2h ago", "live 23 Nov 04:00 by stianh"} {
		if !strings.Contains(v, s) {
			t.Errorf("Deploys screen lacks %q:\n%s", s, v)
		}
	}
	if !strings.Contains(v, "▶ unit u123456") {
		t.Errorf("no CI at the top right:\n%s", v)
	}
}

func TestSecurityScreenWithoutAudits(t *testing.T) {
	v := screen(t, screensFleet(t), "4")
	if !strings.Contains(v, "[4 Security]") || !strings.Contains(v, "not audited") {
		t.Errorf("Security screen:\n%s", v)
	}
}

func TestEscGoesBackToTheFleet(t *testing.T) {
	m := screensFleet(t)
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if next.(Model).screen != screenFleet {
		t.Error("esc didn't go back to the fleet")
	}
}

func TestDumpScreens(t *testing.T) {
	if os.Getenv("VAKT_DUMP") == "" {
		t.Skip("set VAKT_DUMP=1 to print every screen")
	}
	m := screensFleet(t)
	for _, k := range []string{"1", "2", "3", "4"} {
		t.Log("\n" + screen(t, m, k))
	}
	m = m.WithPunchcardLog(func(context.Context, string) (string, error) { return "", nil })
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	next, _ = next.Update(logMsg{"run1", "$ mise run ci\n[check] govulncheck ./...\nNo vulnerabilities found.\n[test] ok  github.com/vt100io/unit/internal/config 0.2s\n[build] go build -trimpath -o bin/unit-status ./cmd/unit-status\n", nil})
	t.Log("\n" + ansi.Strip(next.(Model).View()))
}
