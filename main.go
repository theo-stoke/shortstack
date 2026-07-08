package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"sort"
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
	maxFiles = 10 // file-panel rows shown at once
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
	Status string // A/M/D/R… or ? for untracked
	Path   string
	Add    int // -1 when unknown (binary or untracked)
	Del    int
}

type filesMsg struct {
	key   string
	files []fileChange
}

type prInfo struct {
	Number int
	Title  string
	Draft  bool
	CI     string // "pass" | "fail" | "pending" | ""
}

type prsMsg map[string]prInfo

type tickMsg struct{}
type prTickMsg struct{}
type spinMsg struct{}

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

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
	files      map[string][]fileChange // filesKey() -> changed files
	collapsed  map[string]bool         // file-panel directories folded shut
	prs        map[string]prInfo       // branch name -> PR number + CI state
	busy       string                  // label of in-flight command; "" when idle
	busyStart  time.Time
	spin       int
	showHelp   bool
	confirm    string // branch pending delete; "" when none
	lastMsg    string
	lastOut    string // output of last failed command
	width      int
	height     int
}

// start marks an async command as running and kicks off the spinner.
func (m *model) start(label string, name string, args ...string) tea.Cmd {
	m.busy = label
	m.busyStart = time.Now()
	return tea.Batch(runCmd(label, name, args...), spinTick())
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

// execCmd hands the terminal to an interactive command — editors, pagers and
// gt prompts all work; shortstack resumes when it exits.
func execCmd(label string, name string, args ...string) tea.Cmd {
	return tea.ExecProcess(exec.Command(name, args...), func(err error) tea.Msg {
		return doneMsg{label, "", err}
	})
}

// prCmd fetches PR numbers and CI rollups for all open PRs in one gh call.
// ponytail: PR/CI data only lives server-side; gh is already authenticated
// and Graphite shows the same GitHub checks.
func prCmd() tea.Cmd {
	return func() tea.Msg {
		out, err := exec.Command("gh", "pr", "list",
			"--json", "number,title,isDraft,headRefName,statusCheckRollup", "--limit", "200").Output()
		if err != nil {
			return prsMsg(nil)
		}
		var raw []struct {
			Number            int    `json:"number"`
			Title             string `json:"title"`
			IsDraft           bool   `json:"isDraft"`
			HeadRefName       string `json:"headRefName"`
			StatusCheckRollup []struct {
				Status     string `json:"status"`     // CheckRun: COMPLETED, IN_PROGRESS…
				Conclusion string `json:"conclusion"` // CheckRun: SUCCESS, FAILURE…
				State      string `json:"state"`      // StatusContext: SUCCESS, PENDING…
			} `json:"statusCheckRollup"`
		}
		if json.Unmarshal(out, &raw) != nil {
			return prsMsg(nil)
		}
		prs := prsMsg{}
		for _, p := range raw {
			ci := ""
			for _, c := range p.StatusCheckRollup {
				outcome := c.Conclusion
				if c.State != "" {
					outcome = c.State
				}
				if c.Status != "" && c.Status != "COMPLETED" {
					outcome = "PENDING"
				}
				switch outcome {
				case "FAILURE", "ERROR", "TIMED_OUT":
					ci = "fail"
				case "PENDING", "IN_PROGRESS", "QUEUED", "EXPECTED", "":
					if ci != "fail" {
						ci = "pending"
					}
				default: // SUCCESS, SKIPPED, NEUTRAL, CANCELLED, STALE
					if ci == "" {
						ci = "pass"
					}
				}
			}
			prs[p.HeadRefName] = prInfo{p.Number, p.Title, p.IsDraft, ci}
		}
		return prs
	}
}

// filesCmd fetches the changed files for a filesKey: either a branch's
// base..tip range, or "@dirty…" for the working tree (staged + unstaged +
// untracked).
func filesCmd(key string) tea.Cmd {
	return func() tea.Msg {
		status := map[string]string{}
		numstatArgs := []string{"diff", "--numstat", key}
		if strings.HasPrefix(key, "@dirty") {
			numstatArgs = []string{"diff", "--numstat", "HEAD"}
			if out, err := exec.Command("git", "status", "--porcelain").Output(); err == nil {
				for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
					if len(l) < 4 {
						continue
					}
					p := l[3:]
					if _, renamed, ok := strings.Cut(p, " -> "); ok {
						p = renamed
					}
					letter := strings.TrimSpace(l[:2])[:1] // "M ", " M", "??" → M/M/?
					status[p] = letter
				}
			}
		} else if out, err := exec.Command("git", "diff", "--name-status", key).Output(); err == nil {
			for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				parts := strings.Split(l, "\t")
				if len(parts) >= 2 {
					status[parts[len(parts)-1]] = parts[0][:1]
				}
			}
		}

		seen := map[string]bool{}
		var files []fileChange
		out, _ := exec.Command("git", numstatArgs...).Output()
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
			seen[f.Path] = true
			files = append(files, f)
		}
		// untracked files appear in status but never in numstat
		for p, s := range status {
			if !seen[p] {
				files = append(files, fileChange{Path: p, Status: s, Add: -1, Del: -1})
			}
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
		return filesMsg{key, files}
	}
}

func tick() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func prTick() tea.Cmd {
	return tea.Tick(60*time.Second, func(time.Time) tea.Msg { return prTickMsg{} })
}

func spinTick() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return spinMsg{} })
}

func (m model) Init() tea.Cmd {
	return tea.Batch(loadCmd, tick(), prCmd(), prTick())
}

func (m model) selected() *Branch {
	if m.state == nil || len(m.state.Branches) == 0 || m.cursor >= len(m.state.Branches) {
		return nil
	}
	return &m.state.Branches[m.cursor]
}

// filesKey identifies the diff shown for the selected row: a branch's
// recorded base..tip, or a fingerprint of the working tree for the
// "Uncommitted changes" pseudo-row (so the cache refreshes as files change).
func (m model) filesKey() string {
	b := m.selected()
	if b == nil || b.IsTrunk {
		return ""
	}
	if b.Name == "" {
		return "@dirty:" + strings.Join(m.state.Dirty, "|")
	}
	if b.BaseRev == "" {
		return ""
	}
	return b.BaseRev + ".." + b.TipRev
}

func (m model) selectedFiles() []fileChange {
	if key := m.filesKey(); key != "" {
		return m.files[key]
	}
	return nil
}

// ensureFiles fetches the selected row's file list if it isn't cached.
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

// panelRow is one line of the files panel: a directory header or a file.
type panelRow struct {
	dir   bool
	key   string // directory path (toggle target / file's parent)
	label string // dir path, or file basename
	n     int    // files under a dir header
	f     fileChange
}

// buildRows groups files under directory headers; collapsed dirs hide their
// files. Files are pre-sorted by path, so each dir's files are contiguous.
func buildRows(files []fileChange, collapsed map[string]bool) []panelRow {
	counts := map[string]int{}
	for _, f := range files {
		counts[path.Dir(f.Path)]++
	}
	var rows []panelRow
	last := "\x00"
	for _, f := range files {
		dir := path.Dir(f.Path)
		if dir != last {
			if dir != "." {
				rows = append(rows, panelRow{dir: true, key: dir, label: dir, n: counts[dir]})
			}
			last = dir
		}
		if dir == "." || !collapsed[dir] {
			rows = append(rows, panelRow{key: dir, label: path.Base(f.Path), f: f})
		}
	}
	return rows
}

func (m model) panelRows() []panelRow {
	return buildRows(m.selectedFiles(), m.collapsed)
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
	if name == "" || name == m.state.Current {
		return nil
	}
	// ponytail: git switch, not gt checkout — same result, ~400ms faster
	return m.start("checkout "+name, "git", "switch", name)
}

func (m *model) openPR() tea.Cmd {
	b := m.selected()
	if b == nil || b.IsTrunk || b.Name == "" || m.busy != "" || m.state.PRBase == "" {
		return nil
	}
	if pi, ok := m.prs[b.Name]; ok { // number already known from gh pr list
		url := fmt.Sprintf("%s/%d", m.state.PRBase, pi.Number)
		return runCmd("open "+url, "open", url)
	}
	m.busy = "open " + b.Name
	m.busyStart = time.Now()
	name, prBase := b.Name, m.state.PRBase
	return func() tea.Msg { // fallback: resolve the number via gh pr view
		label := "open " + name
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

// diffPager picks the pager for the diff view: the user's own git pager when
// configured, delta when installed, else less without quit-at-eof so short
// diffs don't flash by and vanish.
func diffPager() string {
	if out, _ := exec.Command("git", "config", "--get", "core.pager").Output(); strings.TrimSpace(string(out)) != "" {
		return "" // respect the user's own config
	}
	if _, err := exec.LookPath("delta"); err == nil {
		return "delta --paging=always --line-numbers"
	}
	return "less -+F -RX"
}

// diff hands the terminal to `git diff` in a real pager. file == "" diffs the
// whole selection.
func (m model) diff(file string) tea.Cmd {
	key := m.filesKey()
	if key == "" {
		return nil
	}
	var args []string
	if pager := diffPager(); pager != "" {
		args = append(args, "-c", "core.pager="+pager)
	}
	untracked := false
	if file != "" {
		for _, f := range m.selectedFiles() {
			if f.Path == file && f.Status == "?" {
				untracked = true
			}
		}
	}
	switch {
	case untracked: // not in HEAD; --no-index shows the whole file as added
		args = append(args, "diff", "--no-index", "--", "/dev/null", file)
	case strings.HasPrefix(key, "@dirty"):
		args = append(args, "diff", "HEAD")
	default:
		args = append(args, "diff", key)
	}
	if file != "" && !untracked {
		args = append(args, "--", file)
	}
	// --no-index exits 1 whenever the files differ, so ignore the exit code
	return tea.ExecProcess(exec.Command("git", args...), func(error) tea.Msg {
		return doneMsg{"diff", "", nil}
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
	return execCmd("edit "+file, parts[0], parts[1:]...)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

	case tickMsg:
		if m.busy == "" {
			return m, tea.Batch(tick(), loadCmd, m.ensureFiles())
		}
		return m, tick()

	case prTickMsg:
		return m, tea.Batch(prTick(), prCmd())

	case spinMsg:
		if m.busy != "" {
			m.spin++
			return m, spinTick()
		}

	case prsMsg:
		if msg != nil {
			m.prs = msg
		}

	case loadedMsg:
		prev := "\x00" // matches nothing; "" would be the pseudo-row
		if b := m.selected(); b != nil {
			prev = b.Name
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
		return m, tea.Batch(loadCmd, prCmd())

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
			top := m.listTopWithHint()
			if i := start + (msg.Y-top)/2; i >= start && i < end && msg.Y >= top {
				if i == m.cursor {
					return m, m.checkout(i) // second click on a row checks it out
				}
				m.setCursor(i)
				return m, m.ensureFiles()
			}
		case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonRight:
			start, end := m.window()
			top := m.listTopWithHint()
			if i := start + (msg.Y-top)/2; i >= start && i < end && msg.Y >= top {
				m.setCursor(i)
				return m, m.openPR()
			}
		}

	case tea.KeyMsg:
		if m.showHelp { // any key closes the help overlay
			if msg.String() == "q" || msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			m.showHelp = false
			return m, nil
		}
		if msg.String() == "?" {
			m.showHelp = true
			return m, nil
		}
		if m.confirm != "" { // pending delete confirmation
			name := m.confirm
			m.confirm = ""
			if msg.String() == "y" {
				return m, m.start("delete "+name, "gt", "delete", "-f", "--no-interactive", name)
			}
			return m, nil
		}

		if m.focus == focusFiles {
			rows := m.panelRows()
			var row *panelRow
			if m.fileCursor < len(rows) {
				row = &rows[m.fileCursor]
			}
			switch msg.String() {
			case "q", "ctrl+c":
				return m, tea.Quit
			case "j", "down":
				if m.fileCursor < len(rows)-1 {
					m.fileCursor++
				}
			case "k", "up":
				if m.fileCursor > 0 {
					m.fileCursor--
				}
			case "enter", "v", " ":
				if row == nil {
					break
				}
				if row.dir {
					if m.collapsed == nil {
						m.collapsed = map[string]bool{}
					}
					m.collapsed[row.key] = !m.collapsed[row.key]
					if n := len(m.panelRows()); m.fileCursor >= n {
						m.fileCursor = max(n-1, 0)
					}
				} else if msg.String() != " " {
					return m, m.diff(row.f.Path)
				}
			case "e":
				if row != nil && !row.dir {
					return m, m.edit(row.f.Path)
				}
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
			if len(m.panelRows()) > 0 {
				m.focus = focusFiles
			}
		case "v":
			return m, m.diff("")
		case "R":
			return m, tea.Batch(loadCmd, prCmd())
		case "enter":
			return m, m.checkout(m.cursor)
		case "o":
			return m, m.openPR()
		case "y":
			if b := m.selected(); b != nil && b.Name != "" {
				return m, copyCmd(b.Name)
			}
		case "d":
			if b := m.selected(); b != nil && !b.IsTrunk && b.Name != "" && m.busy == "" {
				m.confirm = b.Name
			}
		case "n": // new branch stacked on the current one (stages all)
			if m.busy == "" {
				return m, execCmd("create", "gt", "create", "-a")
			}
		case "c": // new commit on the current branch (stages all), restacks upstack
			if m.busy == "" {
				return m, execCmd("commit", "gt", "modify", "-c", "-a")
			}
		case "a": // amend into the current branch tip (stages all), restacks upstack
			if m.busy == "" {
				return m, execCmd("amend", "gt", "modify", "-a")
			}
		case "A": // absorb hunks into the right commits downstack
			if m.busy == "" {
				return m, execCmd("absorb", "gt", "absorb", "-a")
			}
		case "u": // undo the most recent gt mutation
			if m.busy == "" {
				return m, execCmd("undo", "gt", "undo")
			}
		case "C": // continue a conflict-halted gt command
			if m.busy == "" && m.state != nil && m.state.Conflict {
				return m, execCmd("continue", "gt", "continue")
			}
		case "X": // abort a conflict-halted gt command
			if m.busy == "" && m.state != nil && m.state.Conflict {
				return m, execCmd("abort", "gt", "abort")
			}
		case "s":
			if m.busy == "" {
				// -f: delete merged/closed branches without prompting (prompts
				// are suppressed by --no-interactive, so without -f they'd survive)
				return m, m.start("gt sync", "gt", "sync", "--no-interactive", "-f")
			}
		case "S":
			if m.busy == "" {
				// --no-edit: new PRs get their commit message as title/body
				return m, m.start("gt submit", "gt", "submit", "--stack", "--no-interactive", "--no-edit")
			}
		case "r":
			if m.busy == "" {
				return m, m.start("gt restack", "gt", "restack", "--no-interactive")
			}
		}
	}
	return m, nil
}

func copyCmd(name string) tea.Cmd {
	return func() tea.Msg {
		cmd := exec.Command("pbcopy") // ponytail: macOS only
		cmd.Stdin = strings.NewReader(name)
		return doneMsg{"copied " + name, "", cmd.Run()}
	}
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
	case "A", "?":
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

// filesView renders the selected row's changed files in a border box: files
// grouped under directory headers, +/- counts on the right.
func (m model) filesView() string {
	b := m.selected()
	if b == nil || b.IsTrunk {
		return ""
	}
	files := m.selectedFiles()
	rows := buildRows(files, m.collapsed)
	label := b.Name
	if label == "" {
		label = "uncommitted"
	}
	inner := m.width - 4 // border + padding
	var s strings.Builder
	s.WriteString(dimStyle.Render(fmt.Sprintf("Files — %s (%d)", label, len(files))))
	if len(rows) == 0 {
		s.WriteString("\n" + dimStyle.Render("no changes"))
	}
	off := 0
	if len(rows) > maxFiles {
		off = min(max(m.fileCursor-maxFiles/2, 0), len(rows)-maxFiles)
	}
	for i := off; i < min(off+maxFiles, len(rows)); i++ {
		r := rows[i]
		focused := m.focus == focusFiles && i == m.fileCursor

		if r.dir {
			arrow := "▾ "
			if m.collapsed[r.key] {
				arrow = fmt.Sprintf("▸ (%d) ", r.n)
			}
			line := arrow + r.label + "/"
			if focused {
				s.WriteString("\n" + selectedStyle.Render(line+strings.Repeat(" ", max(inner-lipgloss.Width(line), 0))))
			} else {
				s.WriteString("\n" + dimStyle.Render(line))
			}
			continue
		}

		countsPlain := "bin"
		if r.f.Status == "?" {
			countsPlain = "new"
		}
		counts := dimStyle.Render(countsPlain)
		if r.f.Add >= 0 {
			countsPlain = fmt.Sprintf("+%d −%d", r.f.Add, r.f.Del)
			counts = okStyle.Render(fmt.Sprintf("+%d", r.f.Add)) + " " + errStyle.Render(fmt.Sprintf("−%d", r.f.Del))
		}
		indent := "  "
		if r.key == "." {
			indent = ""
		}
		left := fmt.Sprintf("%s%-2s %s", indent, r.f.Status, r.label)
		pad := max(inner-lipgloss.Width(left)-lipgloss.Width(countsPlain), 1)
		if focused {
			s.WriteString("\n" + selectedStyle.Render(left+strings.Repeat(" ", pad)+countsPlain))
		} else {
			s.WriteString("\n" + statusColor(r.f.Status).Render(left) + strings.Repeat(" ", pad) + counts)
		}
	}
	if len(rows) > maxFiles {
		s.WriteString("\n" + dimStyle.Render(fmt.Sprintf("… %d more", len(rows)-maxFiles)))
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
// row, error output, status line, and the key help.
func (m model) bottomView() string {
	var b strings.Builder
	if fv := m.filesView(); fv != "" {
		b.WriteString(fv + "\n")
	}
	if m.state.Conflict {
		b.WriteString(errStyle.Bold(true).Render("⚠ rebase conflict — fix the files, then") + " " +
			helpKey("C", "continue") + dimStyle.Render(" · ") + helpKey("X", "abort") + "\n")
	}
	if m.lastOut != "" {
		b.WriteString(errStyle.Render(tail(m.lastOut, 6)) + "\n\n")
	}
	status := m.lastMsg
	if m.busy != "" {
		status = dimStyle.Render(fmt.Sprintf("%s %s… %ds",
			spinFrames[m.spin%len(spinFrames)], m.busy, int(time.Since(m.busyStart).Seconds())))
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
			helpKey("j/k", "move"), helpKey("enter/v", "diff"), helpKey("space", "fold dir"),
			helpKey("e", "edit"), helpKey("tab/esc", "back"), helpKey("q", "quit"),
		}, m.width))
	} else {
		b.WriteString(wrapHelp([]string{
			helpKey("?", "help"), helpKey("enter", "checkout"), helpKey("tab", "files"),
			helpKey("v", "diff"), helpKey("n", "new"), helpKey("s", "sync"),
			helpKey("S", "submit"), helpKey("q", "quit"),
		}, m.width))
	}
	return b.String()
}

// window returns the [start, end) slice of branches visible in the list area.
// Each branch takes two screen lines: its row plus the rail connector below.
func (m model) window() (int, int) {
	n := len(m.state.Branches)
	avail := (m.height - listTop - lipgloss.Height(m.bottomView()) - 1) / 2
	if n > avail {
		avail-- // reserve a line for the ↑/↓ scroll hints
	}
	if avail < 3 {
		avail = 3
	}
	if n <= avail {
		return 0, n
	}
	start := min(max(m.cursor-avail/2, 0), n-avail)
	return start, start + avail
}

// listTopWithHint is where branch rows start on screen: one lower when the
// "↑ n more" hint line is shown.
func (m model) listTopWithHint() int {
	if start, _ := m.window(); start > 0 {
		return listTop + 1
	}
	return listTop
}

func (m model) helpView() string {
	h := func(k, l string) string {
		return "  " + keyStyle.Render(fmt.Sprintf("%-16s", k)) + labelStyle.Render(l)
	}
	lines := []string{
		boldStyle.Render("Stack"),
		h("j/k · wheel", "move"),
		h("enter · click", "checkout"),
		h("tab", "files panel"),
		h("v", "diff branch"),
		h("o · right-click", "open PR in Graphite"),
		h("y", "copy branch name"),
		"",
		boldStyle.Render("Change"),
		h("n", "new stacked branch (gt create -a)"),
		h("c", "commit onto current branch (gt modify -c -a)"),
		h("a", "amend current branch (gt modify -a)"),
		h("A", "absorb into downstack commits (gt absorb -a)"),
		h("d", "delete branch (asks to confirm)"),
		h("u", "undo the last gt operation"),
		h("s", "sync + prune merged"),
		h("S", "submit stack"),
		h("r", "restack"),
		h("C / X", "continue / abort a conflicted rebase"),
		"",
		boldStyle.Render("Files panel"),
		h("enter · v", "diff file"),
		h("space", "fold directory"),
		h("e", "open in $EDITOR"),
		"",
		boldStyle.Render("Legend"),
		labelStyle.Render("  ● current · ◌ uncommitted · ⟳ needs restack · ⇡ needs submit · ✓ clean"),
		labelStyle.Render("  CI dot: green pass · red fail · yellow running · yellow #123 = draft PR"),
		"",
		dimStyle.Render("  R reload · any key closes help · q quits"),
	}
	return panelStyle.Width(max(m.width-2, 40)).Render(strings.Join(lines, "\n"))
}

// row renders one branch line: margin, rail gutter, subject, then markers,
// CI dot, PR number and time on the right — padded to the full terminal
// width. Rails are uniform width, so every subject starts in the same column.
func (m model) row(i int) string {
	br := m.state.Branches[i]
	current := br.Name != "" && br.Name == m.state.Current
	pseudo := br.Name == "" && !br.IsTrunk // the "Uncommitted changes" row

	rail := []rune(br.Rail)
	dotIdx := br.Col * 2
	pre, post := string(rail[:dotIdx]), string(rail[dotIdx+1:])
	dot := "○"
	switch {
	case current:
		dot = "●"
	case pseudo:
		dot = "◌"
	}

	subject := br.Subject
	if br.IsTrunk || subject == "" {
		subject = br.Name
	}
	pi, hasPR := m.prs[br.Name]
	if hasPR && !br.IsTrunk && !pseudo && pi.Title != "" {
		subject = pi.Title // the sidebar shows PR titles once submitted
	}

	margin := "  "
	if current {
		margin = "▸ "
	}

	marks := " "
	switch {
	case pseudo, br.IsTrunk:
	case br.NeedsRestack:
		marks = "⟳"
	case br.NeedsSubmit:
		marks = "⇡"
	default:
		marks = "✓"
	}

	ci, ciStyled := " ", " "
	pr := "      " // 6 cells, width of "#12345"
	prStyle := dimStyle
	if hasPR && !br.IsTrunk && !pseudo {
		pr = fmt.Sprintf("#%-5d", pi.Number)
		if pi.Draft {
			prStyle = dirtyStyle // yellow number = draft PR
		}
		switch pi.CI {
		case "pass":
			ci, ciStyled = "●", okStyle.Render("●")
		case "fail":
			ci, ciStyled = "●", errStyle.Render("●")
		case "pending":
			ci, ciStyled = "●", restackStyle.Render("●")
		}
	}
	when := fmt.Sprintf("%4s", relTime(br.Time))
	right := marks + " " + ci + " " + pr + " " + when + " "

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
	switch {
	case current:
		styledDot = currentStyle.Render(dot)
		margin = currentStyle.Render(margin)
		subject = boldStyle.Render(subject)
	case pseudo:
		styledDot = dirtyStyle.Render(dot)
		subject = dirtyStyle.Render(subject)
	}
	return margin + railStyle.Render(pre) + styledDot + railStyle.Render(post) + " " + subject +
		strings.Repeat(" ", pad) + markStyle.Render(marks) + " " + ciStyled + " " +
		prStyle.Render(pr) + " " + dimStyle.Render(when) + " "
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

	if m.showHelp {
		return header + "\n\n" + m.helpView()
	}

	start, end := m.window()
	n := len(m.state.Branches)
	rows := make([]string, 0, 2*(end-start)+2)
	if start > 0 {
		rows = append(rows, dimStyle.Render(fmt.Sprintf("    ↑ %d more", start)))
	}
	for i := start; i < end; i++ {
		rows = append(rows, m.row(i))
		if i < end-1 && m.state.Branches[i].RailBelow != "" {
			rows = append(rows, "  "+railStyle.Render(m.state.Branches[i].RailBelow))
		}
	}
	if end < n {
		rows = append(rows, dimStyle.Render(fmt.Sprintf("    ↓ %d more", n-end)))
	}
	if n == 1 { // just trunk: nothing stacked yet
		rows = append(rows, "", dimStyle.Render("    no stacked branches — press n to create one"))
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
		return
	}

	if _, err := tea.NewProgram(model{}, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "shortstack:", err)
		os.Exit(1)
	}
}
