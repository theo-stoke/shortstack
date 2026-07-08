package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("252")).Background(lipgloss.Color("236")).Padding(0, 1)
	selectedStyle = lipgloss.NewStyle().Background(lipgloss.Color("237"))
	currentStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
	boldStyle     = lipgloss.NewStyle().Bold(true)
	dimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
	keyStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("252"))
	labelStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("246"))
	railStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	restackStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	submitStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("111"))
	okStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	dirtyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("179"))
)

const (
	listTop  = 2  // rows above the branch list: title + blank line
	maxFiles = 10 // files shown in the panel at once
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

type fileChange struct {
	Status string // A/M/D/R…
	Path   string
	Add    int // -1 for binary files
	Del    int
}

type filesMsg struct {
	key   string
	files []fileChange
}

type tickMsg struct{}

const (
	focusBranches = iota
	focusFiles
)

type model struct {
	state      *RepoState
	err        error
	cursor     int
	focus      int
	fileCursor int
	files      map[string][]fileChange // "base..tip" -> changed files
	busy       string                  // label of in-flight command; "" when idle
	confirm    string                  // branch pending delete; "" when none
	lastMsg    string
	lastOut    string // output of last failed command
	width      int
	height     int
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

// openCmd resolves the branch's PR number via gh and opens its Graphite page.
// ponytail: PR numbers only live server-side; gh is the cheapest local oracle.
func openCmd(prBase, name string) tea.Cmd {
	return func() tea.Msg {
		label := "open " + name
		if prBase == "" {
			return doneMsg{label, "no github remote", fmt.Errorf("no github remote")}
		}
		out, err := exec.Command("gh", "pr", "view", name, "--json", "number", "-q", ".number").CombinedOutput()
		if err != nil {
			return doneMsg{label, "no PR found for " + name + ": " + strings.TrimSpace(string(out)), err}
		}
		url := prBase + "/" + strings.TrimSpace(string(out))
		// ponytail: macOS `open`; wire xdg-open if this ever runs on linux
		if err := exec.Command("open", url).Run(); err != nil {
			return doneMsg{label, url, err}
		}
		return doneMsg{label, "", nil}
	}
}

func copyCmd(name string) tea.Cmd {
	return func() tea.Msg {
		cmd := exec.Command("pbcopy") // ponytail: macOS only
		cmd.Stdin = strings.NewReader(name)
		return doneMsg{"copied " + name, "", cmd.Run()}
	}
}

// filesCmd fetches name-status (for A/M/D letters) and numstat (for +/-
// counts) and merges them by path.
func filesCmd(key string) tea.Cmd {
	return func() tea.Msg {
		status := map[string]string{}
		if out, err := exec.Command("git", "diff", "--name-status", key).Output(); err == nil {
			for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				parts := strings.Split(l, "\t")
				if len(parts) >= 2 {
					status[parts[len(parts)-1]] = parts[0][:1]
				}
			}
		}
		var files []fileChange
		out, _ := exec.Command("git", "diff", "--numstat", key).Output()
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			parts := strings.Split(l, "\t")
			if len(parts) != 3 {
				continue
			}
			// ponytail: rename paths ("a => b") won't match name-status or
			// diff by path — shown fine, per-file actions degrade gracefully
			f := fileChange{Path: parts[2], Status: status[parts[2]], Add: -1, Del: -1}
			if f.Status == "" {
				f.Status = "M"
			}
			if parts[0] != "-" {
				f.Add, _ = strconv.Atoi(parts[0])
				f.Del, _ = strconv.Atoi(parts[1])
			}
			files = append(files, f)
		}
		return filesMsg{key, files}
	}
}

func tick() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m model) Init() tea.Cmd {
	return tea.Batch(loadCmd, tick())
}

func (m model) selected() *Branch {
	if m.state == nil || len(m.state.Branches) == 0 || m.cursor >= len(m.state.Branches) {
		return nil
	}
	return &m.state.Branches[m.cursor]
}

func (m model) filesKey() string {
	b := m.selected()
	if b == nil || b.IsTrunk || b.BaseRev == "" {
		return ""
	}
	return b.BaseRev + ".." + b.TipRev
}

// selectedFiles returns the cached file list for the selected branch, or nil
// if it hasn't loaded yet.
func (m model) selectedFiles() []fileChange {
	if key := m.filesKey(); key != "" {
		return m.files[key]
	}
	return nil
}

// ensureFiles fetches the selected branch's file list if it isn't cached.
func (m model) ensureFiles() tea.Cmd {
	key := m.filesKey()
	if key == "" {
		return nil
	}
	if _, ok := m.files[key]; ok {
		return nil
	}
	return filesCmd(key)
}

func (m model) selectedFilePath() string {
	files := m.selectedFiles()
	if len(files) == 0 || m.fileCursor >= len(files) {
		return ""
	}
	return files[m.fileCursor].Path
}

func (m *model) setCursor(i int) {
	if i != m.cursor {
		m.cursor = i
		m.fileCursor = 0
	}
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

func (m *model) openPR() tea.Cmd {
	b := m.selected()
	if b == nil || b.IsTrunk || m.busy != "" {
		return nil
	}
	m.busy = "open " + b.Name
	return openCmd(m.state.PRBase, b.Name)
}

// diff hands the terminal to `git diff` so the user's own pager (delta, less)
// renders it. file == "" diffs the whole branch.
func (m model) diff(file string) tea.Cmd {
	key := m.filesKey()
	if key == "" {
		return nil
	}
	args := []string{"diff", key}
	if file != "" {
		args = append(args, "--", file)
	}
	return tea.ExecProcess(exec.Command("git", args...), func(err error) tea.Msg {
		return doneMsg{"diff", "", err}
	})
}

func (m model) edit(file string) tea.Cmd {
	if file == "" {
		return nil
	}
	ed := os.Getenv("EDITOR")
	if ed == "" {
		ed = "code"
	}
	parts := append(strings.Fields(ed), file)
	return tea.ExecProcess(exec.Command(parts[0], parts[1:]...), func(err error) tea.Msg {
		return doneMsg{"edit " + file, "", err}
	})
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
		return m, m.ensureFiles()

	case filesMsg:
		if m.files == nil {
			m.files = map[string][]fileChange{}
		}
		m.files[msg.key] = msg.files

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
				m.setCursor(m.cursor - 1)
				return m, m.ensureFiles()
			}
		case msg.Button == tea.MouseButtonWheelDown:
			if m.cursor < len(m.state.Branches)-1 {
				m.setCursor(m.cursor + 1)
				return m, m.ensureFiles()
			}
		case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft:
			start, end := m.window()
			if i := start + (msg.Y-listTop)/2; i >= start && i < end && msg.Y >= listTop {
				if i == m.cursor {
					return m, m.checkout(i) // second click on a row checks it out
				}
				m.setCursor(i)
				return m, m.ensureFiles()
			}
		case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonRight:
			start, end := m.window()
			if i := start + (msg.Y-listTop)/2; i >= start && i < end && msg.Y >= listTop {
				m.setCursor(i)
				return m, m.openPR()
			}
		}

	case tea.KeyMsg:
		if m.confirm != "" { // pending delete confirmation
			name := m.confirm
			m.confirm = ""
			if msg.String() == "y" {
				m.busy = "delete " + name
				return m, runCmd(m.busy, "gt", "delete", "-f", "--no-interactive", name)
			}
			return m, nil
		}

		if m.focus == focusFiles {
			files := m.selectedFiles()
			switch msg.String() {
			case "q", "ctrl+c":
				return m, tea.Quit
			case "j", "down":
				if m.fileCursor < len(files)-1 {
					m.fileCursor++
				}
			case "k", "up":
				if m.fileCursor > 0 {
					m.fileCursor--
				}
			case "enter", "v":
				return m, m.diff(m.selectedFilePath())
			case "e":
				return m, m.edit(m.selectedFilePath())
			case "tab", "esc":
				m.focus = focusBranches
			}
			return m, nil
		}

		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "j", "down":
			if m.state != nil && m.cursor < len(m.state.Branches)-1 {
				m.setCursor(m.cursor + 1)
				return m, m.ensureFiles()
			}
		case "k", "up":
			if m.cursor > 0 {
				m.setCursor(m.cursor - 1)
				return m, m.ensureFiles()
			}
		case "g":
			m.setCursor(0)
			return m, m.ensureFiles()
		case "G":
			if m.state != nil {
				m.setCursor(len(m.state.Branches) - 1)
				return m, m.ensureFiles()
			}
		case "tab":
			if len(m.selectedFiles()) > 0 {
				m.focus = focusFiles
			}
		case "v":
			return m, m.diff("")
		case "R":
			return m, loadCmd
		case "enter":
			return m, m.checkout(m.cursor)
		case "o":
			return m, m.openPR()
		case "y":
			if b := m.selected(); b != nil {
				return m, copyCmd(b.Name)
			}
		case "d":
			if b := m.selected(); b != nil && !b.IsTrunk && m.busy == "" {
				m.confirm = b.Name
			}
		case "s":
			if m.busy == "" {
				m.busy = "gt sync"
				// -f: delete merged/closed branches without prompting (prompts
				// are suppressed by --no-interactive, so without -f they'd survive)
				return m, runCmd(m.busy, "gt", "sync", "--no-interactive", "-f")
			}
		case "S":
			if m.busy == "" {
				m.busy = "gt submit"
				// --no-edit: new PRs get their commit message as title/body
				return m, runCmd(m.busy, "gt", "submit", "--stack", "--no-interactive", "--no-edit")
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

func statusColor(status string) lipgloss.Style {
	switch status {
	case "A":
		return okStyle
	case "D":
		return errStyle
	case "R", "C":
		return submitStyle
	default:
		return dirtyStyle // M and friends
	}
}

var panelStyle = lipgloss.NewStyle().
	Border(lipgloss.RoundedBorder()).
	BorderForeground(lipgloss.Color("240")).
	Padding(0, 1)

// filesView renders the changed files of the selected branch in a border box.
func (m model) filesView() string {
	b := m.selected()
	if b == nil || b.IsTrunk {
		return ""
	}
	files := m.selectedFiles()
	inner := m.width - 4 // border + padding
	var s strings.Builder
	s.WriteString(dimStyle.Render(fmt.Sprintf("Files — %s (%d)", b.Name, len(files))))
	if len(files) == 0 {
		s.WriteString("\n" + dimStyle.Render("no changes"))
	}
	off := 0
	if len(files) > maxFiles {
		off = min(max(m.fileCursor-maxFiles/2, 0), len(files)-maxFiles)
	}
	for i := off; i < min(off+maxFiles, len(files)); i++ {
		f := files[i]
		countsPlain := "bin"
		counts := dimStyle.Render(countsPlain)
		if f.Add >= 0 {
			countsPlain = fmt.Sprintf("+%d −%d", f.Add, f.Del)
			counts = okStyle.Render(fmt.Sprintf("+%d", f.Add)) + " " + errStyle.Render(fmt.Sprintf("−%d", f.Del))
		}
		path := f.Path
		if maxPath := inner - 3 - lipgloss.Width(countsPlain) - 1; maxPath > 3 {
			if r := []rune(path); len(r) > maxPath {
				path = "…" + string(r[len(r)-maxPath+1:]) // keep the filename end
			}
		}
		left := fmt.Sprintf("%-2s %s", f.Status, path)
		pad := max(inner-lipgloss.Width(left)-lipgloss.Width(countsPlain), 1)
		if m.focus == focusFiles && i == m.fileCursor {
			s.WriteString("\n" + selectedStyle.Render(left+strings.Repeat(" ", pad)+countsPlain))
		} else {
			s.WriteString("\n" + statusColor(f.Status).Render(left) + strings.Repeat(" ", pad) + counts)
		}
	}
	if len(files) > maxFiles {
		s.WriteString("\n" + dimStyle.Render(fmt.Sprintf("… %d more", len(files)-maxFiles)))
	}
	return panelStyle.Width(max(m.width-2, 20)).Render(s.String())
}

// wrapHelp joins help items with separators, wrapping to the terminal width.
func wrapHelp(items []string, width int) string {
	sep := dimStyle.Render("  ·  ")
	var lines []string
	cur := ""
	for _, it := range items {
		next := it
		if cur != "" {
			next = cur + sep + it
		}
		if width > 0 && lipgloss.Width(next) > width && cur != "" {
			lines = append(lines, cur)
			cur = it
		} else {
			cur = next
		}
	}
	lines = append(lines, cur)
	return strings.Join(lines, "\n")
}

func helpKey(key, label string) string {
	return keyStyle.Render(key) + " " + labelStyle.Render(label)
}

// bottomView renders everything pinned below the list: files of the selected
// branch, uncommitted changes, error output, status line, and the key help.
func (m model) bottomView() string {
	var b strings.Builder
	if fv := m.filesView(); fv != "" {
		b.WriteString(fv + "\n")
	}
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
	if m.confirm != "" {
		status = restackStyle.Render("delete " + m.confirm + "? (y to confirm, any other key to cancel)")
	}
	if status == "" {
		status = " "
	}
	b.WriteString(status + "\n")
	if m.focus == focusFiles {
		b.WriteString(wrapHelp([]string{
			helpKey("j/k", "file"), helpKey("enter/v", "diff"), helpKey("e", "edit"),
			helpKey("tab/esc", "back"), helpKey("q", "quit"),
		}, m.width))
	} else {
		b.WriteString(wrapHelp([]string{
			helpKey("enter", "checkout"), helpKey("tab", "files"), helpKey("v", "diff"),
			helpKey("o", "open PR"), helpKey("y", "copy"), helpKey("d", "delete"),
			helpKey("s", "sync+prune"), helpKey("S", "submit"), helpKey("r", "restack"),
			helpKey("R", "reload"), helpKey("q", "quit"),
		}, m.width))
	}
	return b.String()
}

// window returns the [start, end) slice of branches visible in the list area.
// Each branch takes two screen lines: its row plus the rail connector below.
func (m model) window() (int, int) {
	n := len(m.state.Branches)
	avail := (m.height - listTop - lipgloss.Height(m.bottomView()) - 1) / 2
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
// padded to the full terminal width. Rails are uniform width, so every
// subject starts in the same column.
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

	if m.focus == focusBranches && i == m.cursor {
		return selectedStyle.Render(plain + strings.Repeat(" ", pad) + right)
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
		subject = boldStyle.Render(subject)
	}
	return margin + railStyle.Render(pre) + styledDot + railStyle.Render(post) + " " + subject +
		strings.Repeat(" ", pad) + markStyle.Render(marks) + "  " + dimStyle.Render(fmt.Sprintf("%4s", relTime(br.Time))) + " "
}

func (m model) View() string {
	if m.err != nil {
		return errStyle.Render("shortstack: "+m.err.Error()) + dimStyle.Render("\n\nq to quit")
	}
	if m.state == nil {
		return dimStyle.Render("loading…")
	}

	repo := m.state.Root[strings.LastIndex(m.state.Root, "/")+1:]
	header := titleStyle.Render("SHORTSTACK ▸ " + repo)

	start, end := m.window()
	rows := make([]string, 0, 2*(end-start))
	for i := start; i < end; i++ {
		rows = append(rows, m.row(i))
		if i < end-1 && m.state.Branches[i].RailBelow != "" {
			rows = append(rows, "  "+railStyle.Render(m.state.Branches[i].RailBelow))
		}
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
			fmt.Fprintln(os.Stderr, "shortstack:", err)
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
			fmt.Printf("%s %s %-60s restack=%-5v submit=%-5v %s\n",
				cur, br.Rail, subject, br.NeedsRestack, br.NeedsSubmit, relTime(br.Time))
			if br.RailBelow != "" {
				fmt.Printf("  %s\n", br.RailBelow)
			}
		}
		fmt.Printf("dirty files: %d\n", len(state.Dirty))
		return
	}

	if _, err := tea.NewProgram(model{}, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "shortstack:", err)
		os.Exit(1)
	}
}
