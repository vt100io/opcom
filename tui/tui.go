// Package tui is opcom in the terminal: panels on the left
// drive the content on the right, in the style of lazygit. It asks every
// machine every few seconds and keeps the answers only in memory, so the
// graphs show what happened while you watched, nothing more.
package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/vt100io/opcom"
	"github.com/vt100io/opcom/tailnet"
)

// Every is how often the machines are asked, and PunchcardEvery how often
// Punchcard: builds and audits change by the hour, not the second.
const (
	Every          = 5 * time.Second
	PunchcardEvery = time.Minute
)

// Main runs the control center in a terminal, and prints the plain
// inventory table otherwise, or with -text. cmd/opcom reads the fleet from a
// JSON file; a fleet program can also call it directly:
//
//	tui.Main(ctx, tailnet.LocalDaemon(), opcom.Fleet{Machines: []opcom.Selector{opcom.Host("vt100")}}, args)
func Main(ctx context.Context, tn tailnet.Tailnet, fleet opcom.Fleet, args []string) error {
	ask := func(ctx context.Context) (opcom.Inventory, error) { return opcom.Ask(ctx, tn, fleet) }
	m := New(ask)
	if fleet.Punchcard != "" {
		m = m.WithPunchcard(fleet.Punchcard, func(ctx context.Context) (opcom.Punchcard, error) {
			return opcom.AskPunchcard(ctx, tn, fleet.Punchcard)
		}).WithPunchcardLive(func(ctx context.Context) (opcom.Live, error) {
			return opcom.AskPunchcardLive(ctx, tn, fleet.Punchcard)
		}).WithPunchcardLog(func(ctx context.Context, id string) (string, error) {
			return opcom.AskPunchcardLog(ctx, tn, fleet.Punchcard, id)
		})
	}
	if slices.Contains(args, "-text") || !isTerminal(os.Stdout) {
		inv, err := ask(ctx)
		if err != nil {
			return err
		}
		return inv.WriteText(os.Stdout)
	}
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
	return err
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// Asker asks the fleet once, and PunchcardAsker asks Punchcard once.
type (
	Asker          func(ctx context.Context) (opcom.Inventory, error)
	PunchcardAsker func(ctx context.Context) (opcom.Punchcard, error)
	LiveAsker      func(ctx context.Context) (opcom.Live, error)
	LogAsker       func(ctx context.Context, id string) (string, error)
)

// LogEvery is how often a running build's log is read while it's on screen.
const LogEvery = 2 * time.Second

// Screens, switched with 1-4 like tmux windows. The fleet screen is the
// first, and its overview lists what needs you on all of them.
const (
	screenFleet = iota
	screenCI
	screenDeploys
	screenSecurity
	screens
)

var screenNames = [screens]string{"Fleet", "CI", "Deploys", "Security"}

// Panels on the left of the fleet screen, in order; tab moves between them.
const (
	panelStatus = iota
	panelServices
	panelMachines
	panelChanges
	panels
)

// Model is the control center's state.
type Model struct {
	ask    Asker
	now    func() time.Time
	inv    opcom.Inventory
	err    error
	asked  bool // at least one answer, or error, has come back
	asking bool
	hist   map[string]*history

	// Punchcard, when the fleet has one. pc is its last answer; it's kept
	// when a later ask fails, and pcErr says that one failed.
	askPC    PunchcardAsker
	pcAddr   string
	pc       *opcom.Punchcard
	pcErr    error
	pcAt     time.Time // when Punchcard last answered or failed
	pcAsking bool

	// What Punchcard builds right now, asked as often as the machines.
	askLive    LiveAsker
	live       *opcom.Live
	liveErr    error
	liveAt     time.Time
	liveAsking bool

	// The log of the build selected on the CI screen.
	askLog    LogAsker
	logID     string
	log       string
	logErr    error
	logAt     time.Time
	logAsking bool

	screen    int
	ciSel     int // the selected build on the CI screen, from the newest
	deploySel int // the selected app on the Deploys screen
	secSel    int // the selected app on the Security screen

	focus  int
	sel    int // the selected machine in the Machines panel
	appSel int // the selected app in the Services panel
	// changeSel is the selected change in the Changes panel. It counts
	// from the newest, so it moves when something new happens: the
	// timeline is about now.
	changeSel int
	width     int
	height    int
}

// New returns a control center that asks with ask.
func New(ask Asker) Model {
	return Model{ask: ask, now: time.Now, hist: map[string]*history{}, focus: panelStatus, width: 100, height: 30}
}

// WithPunchcard has m ask Punchcard at addr too, every PunchcardEvery.
func (m Model) WithPunchcard(addr string, ask PunchcardAsker) Model {
	m.askPC, m.pcAddr = ask, addr
	return m
}

// WithPunchcardLive has m ask what Punchcard builds right now, every Every.
func (m Model) WithPunchcardLive(ask LiveAsker) Model {
	m.askLive = ask
	return m
}

// WithPunchcardLog has m read build logs, for the CI screen.
func (m Model) WithPunchcardLog(ask LogAsker) Model {
	m.askLog = ask
	return m
}

type logMsg struct {
	id  string
	log string
	err error
}

// logCmd reads the selected build's log when it isn't read yet, or again
// every LogEvery while the build runs. Only on the CI screen.
func (m *Model) logCmd() tea.Cmd {
	if m.askLog == nil || m.screen != screenCI || m.logAsking {
		return nil
	}
	b, ok := m.selectedBuild()
	if !ok || b.ID == "" {
		return nil
	}
	running := b.Result == ""
	if b.ID == m.logID && !(running && m.now().Sub(m.logAt) >= LogEvery) {
		return nil
	}
	if b.ID != m.logID {
		m.logID, m.log, m.logErr = b.ID, "", nil
	}
	m.logAsking = true
	ask, id := m.askLog, b.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		log, err := ask(ctx, id)
		return logMsg{id, log, err}
	}
}

type liveMsg struct {
	live opcom.Live
	err  error
}

func (m Model) askLiveCmd() tea.Cmd {
	if m.askLive == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), opcom.Timeout)
		defer cancel()
		live, err := m.askLive(ctx)
		return liveMsg{live, err}
	}
}

// pcView is what an app's screen needs to know about Punchcard.
type pcView struct {
	on  bool // the fleet has a Punchcard
	sec secFunc
	err error
}

func (m Model) pcView() pcView { return pcView{m.askPC != nil, m.sec(), m.pcErr} }

type punchcardMsg struct {
	pc  opcom.Punchcard
	err error
}

func (m Model) askPCCmd() tea.Cmd {
	if m.askPC == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		pc, err := m.askPC(ctx)
		return punchcardMsg{pc, err}
	}
}

type inventoryMsg struct {
	inv opcom.Inventory
	err error
}

type tickMsg time.Time

func (m Model) Init() tea.Cmd { return tea.Batch(m.askCmd(), m.askPCCmd(), m.askLiveCmd(), tick()) }

func (m Model) askCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), opcom.Timeout+2*time.Second)
		defer cancel()
		inv, err := m.ask(ctx)
		return inventoryMsg{inv, err}
	}
}

// tick redraws once a second, so "asked 3s ago" stays true.
func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case inventoryMsg:
		m.asking, m.asked = false, true
		m.err = msg.err
		if msg.err == nil {
			m.inv = msg.inv
			m.record(msg.inv)
			m.sel = min(m.sel, max(0, len(m.inv.Machines)-1))
			m.appSel = min(m.appSel, max(0, len(m.apps())-1))
			m.changeSel = min(m.changeSel, max(0, len(m.changes())-1))
		}
	case punchcardMsg:
		m.pcAsking, m.pcAt, m.pcErr = false, m.now(), msg.err
		if msg.err == nil {
			m.pc = &msg.pc
			m.appSel = min(m.appSel, max(0, len(m.apps())-1))
		}
	case logMsg:
		m.logAsking = false
		if msg.id == m.logID {
			m.logAt, m.logErr = m.now(), msg.err
			if msg.err == nil {
				m.log = msg.log
			}
		}
		return m, m.logCmd() // the selection may have moved while it was read
	case liveMsg:
		m.liveAsking, m.liveAt, m.liveErr = false, m.now(), msg.err
		if msg.err == nil {
			m.live = &msg.live
		}
	case tickMsg:
		cmds := []tea.Cmd{tick()}
		if m.askLive != nil && !m.liveAsking && !m.liveAt.IsZero() && m.now().Sub(m.liveAt) >= Every {
			m.liveAsking = true
			cmds = append(cmds, m.askLiveCmd())
		}
		if c := m.logCmd(); c != nil {
			cmds = append(cmds, c)
		}
		if !m.asking && m.asked && m.now().Sub(m.inv.AskedAt) >= Every {
			m.asking = true
			cmds = append(cmds, m.askCmd())
		}
		if m.askPC != nil && !m.pcAsking && !m.pcAt.IsZero() && m.now().Sub(m.pcAt) >= PunchcardEvery {
			m.pcAsking = true
			cmds = append(cmds, m.askPCCmd())
		}
		return m, tea.Batch(cmds...)
	case tea.KeyMsg:
		return m.key(msg.String())
	}
	return m, nil
}

func (m Model) key(k string) (tea.Model, tea.Cmd) {
	next, cmd := m.keyOnly(k)
	nm := next.(Model)
	if c := nm.logCmd(); c != nil {
		return nm, tea.Batch(cmd, c)
	}
	return nm, cmd
}

func (m Model) keyOnly(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "tab":
		m.screen, m.focus = screenFleet, (m.focus+1)%panels
	case "shift+tab":
		m.screen, m.focus = screenFleet, (m.focus+panels-1)%panels
	case "1", "2", "3", "4":
		m.screen = int(k[0] - '1')
	case "esc":
		m.screen, m.focus = screenFleet, panelStatus
	case "down", "j":
		sel, n := m.list()
		*sel = min(*sel+1, max(0, n-1))
	case "up", "k":
		sel, _ := m.list()
		*sel = max(*sel-1, 0)
	case "r":
		var cmds []tea.Cmd
		if !m.asking {
			m.asking = true
			cmds = append(cmds, m.askCmd())
		}
		if m.askPC != nil && !m.pcAsking {
			m.pcAsking = true
			cmds = append(cmds, m.askPCCmd())
		}
		if m.askLive != nil && !m.liveAsking {
			m.liveAsking = true
			cmds = append(cmds, m.askLiveCmd())
		}
		return m, tea.Batch(cmds...)
	}
	return m, nil
}

// list is the selection ↑↓ moves and how many it chooses from. Services
// and Changes have their own; from Status, the arrows go to the machines.
func (m *Model) list() (*int, int) {
	switch m.screen {
	case screenCI:
		return &m.ciSel, len(m.ciItems())
	case screenDeploys:
		return &m.deploySel, len(m.apps())
	case screenSecurity:
		return &m.secSel, len(m.apps())
	}
	switch m.focus {
	case panelServices:
		return &m.appSel, len(m.apps())
	case panelChanges:
		return &m.changeSel, len(m.changes())
	}
	m.focus = panelMachines
	return &m.sel, len(m.inv.Machines)
}

// record keeps each machine's CPU and memory, for the graphs.
func (m Model) record(inv opcom.Inventory) {
	for _, mc := range inv.Machines {
		if mc.Report == nil {
			continue
		}
		h := m.hist[mc.Name]
		if h == nil {
			h = &history{}
			m.hist[mc.Name] = h
		}
		h.add(mc.Report.CPUPercent, mc.Report.Memory.UsedPercent)
	}
}

// history is what a machine said while you watched.
type history struct{ cpu, mem []float64 }

const keep = 40 // samples: 40 × 5s is the last 3⅓ minutes

func (h *history) add(cpu, mem float64) {
	h.cpu = append(h.cpu, cpu)
	h.mem = append(h.mem, mem)
	if len(h.cpu) > keep {
		h.cpu, h.mem = h.cpu[1:], h.mem[1:]
	}
}

func ago(d time.Duration) string {
	switch {
	case d < 2*time.Second:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
