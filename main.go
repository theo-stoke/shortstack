package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("252")).Background(lipgloss.Color("236")).Padding(0, 1)
	selectedStyle = lipgloss.NewStyle().Background(lipgloss.Color("237"))
	currentStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
	dimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
	railStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	restackStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	submitStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("111"))
	okStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	dirtyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("179"))
)

const listTop = 2 // rows above the branch list: title + blank line

type loadedMsg struct {
	state *RepoState
	err   error
}

type doneMsg struct {
	label string
	out   string
	err   error
}

type tickMsg struct{}

type model struct {
	state   *RepoState
	err     error
	cursor  int
	busy    string // label of in-flight command; "" when idle
	lastMsg string
	lastOut string // output of last failed command
	width   int
	height  int
}

func loadCmd() tea.Msg {
	state, err := loadRepoState(".")
	return loadedMsg{state, err}
}

func runCmd(label string, name string, args ...string) tea.Cmd {
	return func() tea.Msg {
		out, err := exec.Command(name, args...).CombinedOutput()
		return doneMsg{label, string(out), err}
	}
}

func tick() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m model) Init() tea.Cmd {
	return tea.Batch(loadCmd, tick())
}

func (m *model) checkout(i int) tea.Cmd {
	if m.busy != "" || m.state == nil || i < 0 || i >= len(m.state.Branches) {
		return nil
	}
	name := m.state.Branches[i].Name
	if name == m.state.Current {
		return nil
	}
	m.busy = "checkout " + name
	// ponytail: git switch, not gt checkout — same result, ~400ms faster
	return runCmd(m.busy, "git", "switch", name)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

	case tickMsg:
		if m.busy == "" {
			return m, tea.Batch(tick(), loadCmd)
		}
		return m, tick()

	case loadedMsg:
		prev := ""
		if m.state != nil && m.cursor < len(m.state.Branches) {
			prev = m.state.Branches[m.cursor].Name
		}
		m.state, m.err = msg.state, msg.err
		if m.state != nil {
			for i, b := range m.state.Branches {
				if b.Name == prev {
					m.cursor = i
					break
				}
			}
			if m.cursor >= len(m.state.Branches) {
				m.cursor = max(len(m.state.Branches)-1, 0)
			}
		}

	case doneMsg:
		m.busy = ""
		if msg.err != nil {
			m.lastMsg = errStyle.Render(msg.label + " failed")
			m.lastOut = strings.TrimSpace(msg.out)
		} else {
			m.lastMsg = okStyle.Render(msg.label + " ✓")
			m.lastOut = ""
		}
		return m, loadCmd

	case tea.MouseMsg:
		if m.state == nil {
			break
		}
		switch {
		case msg.Button == tea.MouseButtonWheelUp:
			if m.cursor > 0 {
				m.cursor--
			}
		case msg.Button == tea.MouseButtonWheelDown:
			if m.cursor < len(m.state.Branches)-1 {
				m.cursor++
			}
		case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft:
			start, end := m.window()
			if i := start + msg.Y - listTop; i >= start && i < end {
				if i == m.cursor {
					return m, m.checkout(i) // second click on a row checks it out
				}
				m.cursor = i
			}
		}

	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "j", "down":
			if m.state != nil && m.cursor < len(m.state.Branches)-1 {
				m.cursor++
			}
		case "k", "up":
			if m.cursor > 0 {
				m.cursor--
			}
		case "g":
			m.cursor = 0
		case "G":
			if m.state != nil {
				m.cursor = len(m.state.Branches) - 1
			}
		case "R":
			return m, loadCmd
		case "enter":
			return m, m.checkout(m.cursor)
		case "s":
			if m.busy == "" {
				m.busy = "gt sync"
				// -f: delete merged/closed branches without prompting (prompts
				// are suppressed by --no-interactive, so without -f they'd survive)
				return m, runCmd(m.busy, "gt", "sync", "--no-interactive", "-f")
			}
		case "r":
			if m.busy == "" {
				m.busy = "gt restack"
				return m, runCmd(m.busy, "gt", "restack", "--no-interactive")
			}
		}
	}
	return m, nil
}

func relTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// bottomView renders everything pinned below the list: uncommitted changes,
// error output, status line, and the key help.
func (m model) bottomView() string {
	var b strings.Builder
	if n := len(m.state.Dirty); n > 0 {
		b.WriteString(dirtyStyle.Render(fmt.Sprintf("  Uncommitted changes (%d)", n)) + "\n")
		show := min(n, 8)
		for _, line := range m.state.Dirty[:show] {
			b.WriteString(dimStyle.Render("    "+line) + "\n")
		}
		if n > show {
			b.WriteString(dimStyle.Render(fmt.Sprintf("    … %d more", n-show)) + "\n")
		}
		b.WriteString("\n")
	}
	if m.lastOut != "" {
		b.WriteString(errStyle.Render(tail(m.lastOut, 6)) + "\n\n")
	}
	status := m.lastMsg
	if m.busy != "" {
		status = dimStyle.Render("⏳ " + m.busy + "…")
	}
	if status == "" {
		status = " "
	}
	b.WriteString(status + "\n")
	b.WriteString(dimStyle.Render("↕/click select · enter checkout · s sync+prune · r restack · R reload · q quit"))
	return b.String()
}

// window returns the [start, end) slice of branches visible in the list area.
func (m model) window() (int, int) {
	n := len(m.state.Branches)
	avail := m.height - listTop - lipgloss.Height(m.bottomView()) - 1
	if avail < 3 {
		avail = 3
	}
	if n <= avail {
		return 0, n
	}
	start := min(max(m.cursor-avail/2, 0), n-avail)
	return start, start + avail
}

// row renders one branch line: margin, rail gutter, subject, markers, time —
// padded to the full terminal width.
func (m model) row(i int) string {
	br := m.state.Branches[i]
	current := br.Name == m.state.Current

	rail := []rune(br.Rail)
	dotIdx := br.Col * 2
	pre, post := string(rail[:dotIdx]), string(rail[dotIdx+1:])
	dot := "○"
	if current {
		dot = "●"
	}

	subject := br.Subject
	if br.IsTrunk || subject == "" {
		subject = br.Name
	}

	margin := "  "
	if current {
		margin = "▸ "
	}

	marks := " "
	switch {
	case br.NeedsRestack:
		marks = "⟳"
	case br.IsTrunk:
	case br.NeedsSubmit:
		marks = "⇡"
	default:
		marks = "✓"
	}
	right := marks + "  " + fmt.Sprintf("%4s", relTime(br.Time)) + " "

	// truncate the subject so the right side always fits
	fixed := lipgloss.Width(margin+pre+dot+post+" ") + lipgloss.Width(right)
	if avail := m.width - fixed; avail > 3 {
		if r := []rune(subject); len(r) > avail {
			subject = string(r[:avail-1]) + "…"
		}
	}

	plain := margin + pre + dot + post + " " + subject
	pad := max(m.width-lipgloss.Width(plain)-lipgloss.Width(right), 1)
	line := plain + strings.Repeat(" ", pad) + right

	if i == m.cursor {
		return selectedStyle.Render(line)
	}

	markStyle := okStyle
	switch {
	case br.NeedsRestack:
		markStyle = restackStyle
	case br.NeedsSubmit:
		markStyle = submitStyle
	}
	styledDot := railStyle.Render(dot)
	if current {
		styledDot = currentStyle.Render(dot)
		margin = currentStyle.Render(margin)
		subject = currentStyle.Render(subject)
	}
	return margin + railStyle.Render(pre) + styledDot + railStyle.Render(post) + " " + subject +
		strings.Repeat(" ", pad) + markStyle.Render(marks) + "  " + dimStyle.Render(fmt.Sprintf("%4s", relTime(br.Time))) + " "
}

func (m model) View() string {
	if m.err != nil {
		return errStyle.Render("stax: "+m.err.Error()) + dimStyle.Render("\n\nq to quit")
	}
	if m.state == nil {
		return dimStyle.Render("loading…")
	}

	repo := m.state.Root[strings.LastIndex(m.state.Root, "/")+1:]
	header := titleStyle.Render("STAX ▸ " + repo)

	start, end := m.window()
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		rows = append(rows, m.row(i))
	}

	top := header + "\n\n" + strings.Join(rows, "\n")
	bottom := m.bottomView()
	gap := m.height - lipgloss.Height(top) - lipgloss.Height(bottom) + 1
	if gap < 1 {
		gap = 1
	}
	return top + strings.Repeat("\n", gap) + bottom
}

func tail(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func main() {
	dump := flag.Bool("dump", false, "print stack state and exit (no TUI)")
	flag.Parse()

	if *dump {
		state, err := loadRepoState(".")
		if err != nil {
			fmt.Fprintln(os.Stderr, "stax:", err)
			os.Exit(1)
		}
		for _, br := range state.Branches {
			cur := " "
			if br.Name == state.Current {
				cur = "▸"
			}
			subject := br.Subject
			if br.IsTrunk || subject == "" {
				subject = br.Name
			}
			fmt.Printf("%s %-10s %-60s restack=%-5v submit=%-5v %s\n",
				cur, br.Rail, subject, br.NeedsRestack, br.NeedsSubmit, relTime(br.Time))
		}
		fmt.Printf("dirty files: %d\n", len(state.Dirty))
		return
	}

	if _, err := tea.NewProgram(model{}, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "stax:", err)
		os.Exit(1)
	}
}
