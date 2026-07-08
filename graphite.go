package main

// Reads Graphite's on-disk metadata (.git/.graphite_cache_persist) directly.
// ponytail: gt is a Node CLI (~400ms per invocation); rendering never shells
// out to it. gt is exec'd only for mutations (sync, restack).

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type branchInfo struct {
	Children             []string `json:"children"`
	BranchRevision       string   `json:"branchRevision"`
	ParentBranchName     string   `json:"parentBranchName"`
	ParentBranchRevision string   `json:"parentBranchRevision"`
	ValidationResult     string   `json:"validationResult"`
	LastSubmittedVersion *struct {
		HeadSha string `json:"headSha"`
	} `json:"lastSubmittedVersion"`
}

type refMeta struct {
	Time    time.Time
	Subject string
}

// Branch is one row in the stack view, in display order (leaves first, trunk last).
type Branch struct {
	Name         string
	Subject      string // tip commit subject; shown instead of the name, like the sidebar
	Col          int    // rail column in the tree gutter
	Rail         string // unstyled gutter cells; '○' placeholder at rune Col*2
	RailBelow    string // connector row under this one; "" on the last row
	IsTrunk      bool
	NeedsRestack bool // parent moved since this branch was stacked
	NeedsSubmit  bool // never submitted, or commits since last submit
	Time         time.Time
	TipRev       string // this branch's recorded revision
	BaseRev      string // recorded parent revision it's stacked on; "" for trunk
}

type RepoState struct {
	Root     string
	Current  string
	PRBase   string // Graphite PR URL prefix; "" when there is no github remote
	Conflict bool   // a rebase is paused mid-conflict (gt continue / gt abort)
	Branches []Branch
	Dirty    []string // git status --porcelain lines
}

func parseCache(data []byte) (map[string]branchInfo, string, error) {
	var cache struct {
		Branches [][2]json.RawMessage `json:"branches"`
	}
	if err := json.Unmarshal(data, &cache); err != nil {
		return nil, "", err
	}
	branches := map[string]branchInfo{}
	trunk := ""
	for _, pair := range cache.Branches {
		var name string
		var info branchInfo
		if json.Unmarshal(pair[0], &name) != nil || json.Unmarshal(pair[1], &info) != nil {
			continue
		}
		branches[name] = info
		if info.ValidationResult == "TRUNK" {
			trunk = name
		}
	}
	if trunk == "" {
		return nil, "", fmt.Errorf("no trunk branch in graphite cache")
	}
	return branches, trunk, nil
}

// displayOrder walks the tree from trunk, children before parents, so the
// deepest branch of each stack renders on top and trunk renders last — then
// paints the rail gutter: a chain shares its parent's column, each extra
// sibling stack forks one column right and curves back in at its parent's row.
func displayOrder(branches map[string]branchInfo, trunk string, meta map[string]refMeta) []Branch {
	rawChildren := func(name string) []string {
		var out []string
		for _, ch := range branches[name].Children {
			if ci, ok := branches[ch]; ok && ci.ValidationResult == "VALID" {
				out = append(out, ch)
			}
		}
		return out
	}

	// newest tip commit anywhere in a subtree, for recency ordering
	newestMemo := map[string]time.Time{}
	var newest func(name string) time.Time
	newest = func(name string) time.Time {
		if t, ok := newestMemo[name]; ok {
			return t
		}
		newestMemo[name] = meta[name].Time // breaks cycles in a corrupt cache
		t := meta[name].Time
		for _, ch := range rawChildren(name) {
			if c := newest(ch); c.After(t) {
				t = c
			}
		}
		newestMemo[name] = t
		return t
	}

	// freshest stack renders on top
	valid := func(name string) []string {
		out := rawChildren(name)
		sort.SliceStable(out, func(i, j int) bool { return newest(out[i]).After(newest(out[j])) })
		return out
	}

	stale := func(name string) bool {
		info := branches[name]
		parent, ok := branches[info.ParentBranchName]
		return ok && info.ParentBranchRevision != parent.BranchRevision
	}

	// column assignment, matching the Graphite sidebar: every stack
	// originates on trunk, so clean stacks sit ON the trunk rail (col 0);
	// stale (needs-restack) ones hang one column right with a dotted rail.
	// Mid-stack forks move right after the previous sibling's subtree width.
	// ponytail: a clean stack's mid-fork can collide with the stale lane at
	// col 1 — switch to per-lane allocation if that ever bites
	cols := map[string]int{}
	laid := map[string]bool{} // guard against cycles in a corrupt cache
	var layout func(name string, col int) int
	layout = func(name string, col int) int {
		if laid[name] {
			return 0
		}
		laid[name] = true
		cols[name] = col
		w := 0
		for _, ch := range valid(name) {
			if name == trunk {
				c := 0
				if stale(ch) {
					c = 1
				}
				layout(ch, c)
			} else {
				w += layout(ch, col+w)
			}
		}
		return max(w, 1)
	}
	layout(trunk, 0)

	var order []string
	walked := map[string]bool{}
	var walk func(name string)
	walk = func(name string) {
		if walked[name] {
			return
		}
		walked[name] = true
		for _, ch := range valid(name) {
			walk(ch)
		}
		order = append(order, name)
	}
	walk(trunk)

	index := map[string]int{}
	ncols := 0
	for i, name := range order {
		index[name] = i
		ncols = max(ncols, cols[name]+1)
	}

	// grid rows alternate: branch rows at 2i, connector rows at 2i+1 — the
	// connector rows are what make the rail read as one continuous line
	grid := make([][]rune, 2*len(order))
	for i := range grid {
		grid[i] = []rune(strings.Repeat(" ", ncols*2))
	}
	for _, name := range order {
		grid[2*index[name]][cols[name]*2] = '○'
	}
	for _, name := range order {
		if name == trunk {
			continue
		}
		p, ok := index[branches[name].ParentBranchName]
		if !ok {
			continue
		}
		c := cols[name] * 2
		vert := '│'
		if stale(name) {
			vert = '┆' // dotted: this branch's base is a stale parent
		}
		for r := 2*index[name] + 1; r < 2*p; r++ {
			if grid[r][c] == ' ' {
				grid[r][c] = vert
			}
		}
		if pc := cols[branches[name].ParentBranchName] * 2; c > pc {
			row := grid[2*p]
			for x := pc + 1; x < c; x++ {
				switch row[x] {
				case ' ':
					row[x] = '─'
				case '╯':
					row[x] = '┴'
				}
			}
			row[c] = '╯'
		}
	}

	out := make([]Branch, len(order))
	for i, name := range order {
		info := branches[name]
		b := Branch{
			Name:    name,
			Subject: meta[name].Subject,
			Col:     cols[name],
			Rail:    string(grid[2*i]), // uniform width: subjects align in a fixed column
			IsTrunk: name == trunk,
			Time:    meta[name].Time,
			TipRev:  info.BranchRevision,
		}
		if i < len(order)-1 {
			b.RailBelow = string(grid[2*i+1])
		}
		if !b.IsTrunk {
			b.BaseRev = info.ParentBranchRevision
			if parent, ok := branches[info.ParentBranchName]; ok {
				b.NeedsRestack = info.ParentBranchRevision != parent.BranchRevision
			}
			b.NeedsSubmit = info.LastSubmittedVersion == nil || info.LastSubmittedVersion.HeadSha != info.BranchRevision
		}
		out[i] = b
	}
	return out
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func loadRepoState(dir string) (*RepoState, error) {
	paths, err := git(dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--git-dir")
	if err != nil {
		return nil, fmt.Errorf("not a git repository")
	}
	lines := strings.SplitN(paths, "\n", 3)
	if len(lines) < 3 {
		return nil, fmt.Errorf("unexpected git rev-parse output")
	}
	root, commonDir, gitDir := lines[0], lines[1], lines[2]

	// rebase state lives in the worktree's own git dir, not the common one
	conflict := false
	for _, d := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(gitDir, d)); err == nil {
			conflict = true
		}
	}

	data, err := os.ReadFile(filepath.Join(commonDir, ".graphite_cache_persist"))
	if err != nil {
		return nil, fmt.Errorf("not a graphite repo (missing .graphite_cache_persist — run `gt init`)")
	}
	branches, trunk, err := parseCache(data)
	if err != nil {
		return nil, err
	}

	meta := map[string]refMeta{}
	if refs, err := git(dir, "for-each-ref", "refs/heads", "--format=%(refname:short)|%(committerdate:unix)|%(subject)"); err == nil {
		for _, line := range strings.Split(refs, "\n") {
			parts := strings.SplitN(line, "|", 3)
			if len(parts) == 3 {
				m := refMeta{Subject: parts[2]}
				if unix, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
					m.Time = time.Unix(unix, 0)
				}
				meta[parts[0]] = m
			}
		}
	}

	current, _ := git(dir, "symbolic-ref", "--short", "-q", "HEAD")

	prBase := ""
	if remote, err := git(dir, "remote", "get-url", "origin"); err == nil {
		// git@github.com:owner/repo.git or https://github.com/owner/repo.git
		if _, path, ok := strings.Cut(remote, "github.com"); ok {
			path = strings.Trim(strings.TrimSuffix(path, ".git"), ":/")
			if strings.Count(path, "/") == 1 {
				prBase = "https://app.graphite.dev/github/pr/" + path
			}
		}
	}

	var dirty []string
	if status, _ := git(dir, "status", "--porcelain"); status != "" {
		dirty = strings.Split(status, "\n")
	}

	list := displayOrder(branches, trunk, meta)
	if len(dirty) > 0 {
		// the working tree sits on top of the checked-out branch, so the
		// "Uncommitted changes" row (Name == "", marking it as a pseudo-
		// branch) renders directly above it, on its rail column; falls back
		// to above trunk when the current branch isn't in the tree
		at := len(list) - 1
		for i, b := range list {
			if b.Name == current {
				at = i
				break
			}
		}
		cur := list[at]
		// start from the connector row above the current branch so other
		// columns' pass-through rails stay unbroken
		tmpl := strings.Repeat(" ", len([]rune(cur.Rail)))
		if at > 0 && list[at-1].RailBelow != "" {
			tmpl = list[at-1].RailBelow
		}
		rail := []rune(tmpl)
		rail[cur.Col*2] = '○'
		below := []rune(tmpl)
		if below[cur.Col*2] == ' ' {
			below[cur.Col*2] = '│'
		}
		pseudo := Branch{
			Subject:   fmt.Sprintf("Uncommitted changes (%d)", len(dirty)),
			Col:       cur.Col,
			Rail:      string(rail),
			RailBelow: string(below),
		}
		list = append(list[:at], append([]Branch{pseudo}, list[at:]...)...)
	}

	return &RepoState{
		Root:     root,
		Current:  current,
		PRBase:   prBase,
		Conflict: conflict,
		Branches: list,
		Dirty:    dirty,
	}, nil
}
