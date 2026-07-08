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
	restackStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	submitStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("111"))
	okStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	dirtyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("179"))
)

type loadedMsg struct {
	state *RepoState
	err   error
}

type doneMsg struct {
	label string
	out   string
	err   error
}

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

func (m model) Init() tea.Cmd {
	return loadCmd
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

	case loadedMsg:
		m.state, m.err = msg.state, msg.err
		if m.state != nil && m.cursor >= len(m.state.Branches) {
			m.cursor = len(m.state.Branches) - 1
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
			if m.busy == "" && m.state != nil && len(m.state.Branches) > 0 {
				name := m.state.Branches[m.cursor].Name
				if name != m.state.Current {
					m.busy = "checkout " + name
					// ponytail: git switch, not gt checkout — same result, ~400ms faster
					return m, runCmd(m.busy, "git", "switch", name)
				}
			}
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

func (m model) View() string {
	if m.err != nil {
		return errStyle.Render("stax: "+m.err.Error()) + dimStyle.Render("\n\nq to quit\n")
	}
	if m.state == nil {
		return dimStyle.Render("loading…\n")
	}

	var b strings.Builder
	b.WriteString(titleStyle.Render("STAX ▸ "+m.state.Root[strings.LastIndex(m.state.Root, "/")+1:]) + "\n\n")

	nameW := 0
	for _, br := range m.state.Branches {
		if len(br.Name) > nameW {
			nameW = len(br.Name)
		}
	}

	rows := make([]string, len(m.state.Branches))
	for i, br := range m.state.Branches {
		bullet := "◯"
		name := br.Name
		if br.Name == m.state.Current {
			bullet = currentStyle.Render("◉")
			name = currentStyle.Render(fmt.Sprintf("%-*s", nameW, name))
		} else {
			name = fmt.Sprintf("%-*s", nameW, name)
		}
		marks := "  "
		switch {
		case br.NeedsRestack:
			marks = restackStyle.Render("⟳ ")
		case br.IsTrunk:
		case br.NeedsSubmit:
			marks = submitStyle.Render("⇡ ")
		default:
			marks = okStyle.Render("✓ ")
		}
		line := fmt.Sprintf("  %s %s  %s%s", bullet, name, marks, dimStyle.Render(fmt.Sprintf("%4s", relTime(br.Time))))
		if i == m.cursor {
			line = selectedStyle.Render(line)
		}
		rows[i] = line
	}

	// window the list around the cursor if the terminal is short
	overhead := 7 + min(len(m.state.Dirty), 9)
	if m.height > 0 && len(rows) > m.height-overhead {
		avail := max(m.height-overhead, 3)
		start := min(max(m.cursor-avail/2, 0), len(rows)-avail)
		rows = rows[start : start+avail]
	}
	b.WriteString(strings.Join(rows, "\n") + "\n")

	if n := len(m.state.Dirty); n > 0 {
		b.WriteString("\n" + dirtyStyle.Render(fmt.Sprintf("  Uncommitted changes (%d)", n)) + "\n")
		show := min(n, 8)
		for _, line := range m.state.Dirty[:show] {
			b.WriteString(dimStyle.Render("    "+line) + "\n")
		}
		if n > show {
			b.WriteString(dimStyle.Render(fmt.Sprintf("    … %d more", n-show)) + "\n")
		}
	}

	if m.lastOut != "" {
		b.WriteString("\n" + errStyle.Render(tail(m.lastOut, 6)) + "\n")
	}

	status := m.lastMsg
	if m.busy != "" {
		status = dimStyle.Render("⏳ " + m.busy + "…")
	}
	b.WriteString("\n" + status + "\n")
	b.WriteString(dimStyle.Render("enter checkout · s sync · r restack · R reload · q quit") + "\n")
	return b.String()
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
				cur = "*"
			}
			fmt.Printf("%s %-40s depth=%d restack=%-5v submit=%-5v %s\n",
				cur, br.Name, br.Depth, br.NeedsRestack, br.NeedsSubmit, relTime(br.Time))
		}
		fmt.Printf("dirty files: %d\n", len(state.Dirty))
		return
	}

	if _, err := tea.NewProgram(model{}, tea.WithAltScreen()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "stax:", err)
		os.Exit(1)
	}
}
