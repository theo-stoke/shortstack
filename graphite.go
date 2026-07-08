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
	IsTrunk      bool
	NeedsRestack bool // parent moved since this branch was stacked
	NeedsSubmit  bool // never submitted, or commits since last submit
	Submitted    bool // submitted at least once
	Time         time.Time
}

type RepoState struct {
	Root     string
	Current  string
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
	valid := func(name string) []string {
		var out []string
		for _, ch := range branches[name].Children {
			if ci, ok := branches[ch]; ok && ci.ValidationResult == "VALID" {
				out = append(out, ch)
			}
		}
		return out
	}

	// column assignment: first child continues the parent's column, each
	// later sibling starts after the previous sibling's subtree width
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
			w += layout(ch, col+w)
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

	grid := make([][]rune, len(order))
	for i := range grid {
		grid[i] = []rune(strings.Repeat(" ", ncols*2))
	}
	for _, name := range order {
		grid[index[name]][cols[name]*2] = '○'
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
		for r := index[name] + 1; r < p; r++ {
			if grid[r][c] == ' ' {
				grid[r][c] = '│'
			}
		}
		if pc := cols[branches[name].ParentBranchName] * 2; c > pc {
			for x := pc + 1; x < c; x++ {
				switch grid[p][x] {
				case ' ':
					grid[p][x] = '─'
				case '╯':
					grid[p][x] = '┴'
				}
			}
			grid[p][c] = '╯'
		}
	}

	out := make([]Branch, len(order))
	for i, name := range order {
		info := branches[name]
		b := Branch{
			Name:    name,
			Subject: meta[name].Subject,
			Col:     cols[name],
			Rail:    strings.TrimRight(string(grid[i]), " "),
			IsTrunk: name == trunk,
			Time:    meta[name].Time,
		}
		if !b.IsTrunk {
			if parent, ok := branches[info.ParentBranchName]; ok {
				b.NeedsRestack = info.ParentBranchRevision != parent.BranchRevision
			}
			b.Submitted = info.LastSubmittedVersion != nil
			b.NeedsSubmit = !b.Submitted || info.LastSubmittedVersion.HeadSha != info.BranchRevision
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
	paths, err := git(dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("not a git repository")
	}
	root, gitDir, _ := strings.Cut(paths, "\n")

	data, err := os.ReadFile(filepath.Join(gitDir, ".graphite_cache_persist"))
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

	var dirty []string
	if status, _ := git(dir, "status", "--porcelain"); status != "" {
		dirty = strings.Split(status, "\n")
	}

	return &RepoState{
		Root:     root,
		Current:  current,
		Branches: displayOrder(branches, trunk, meta),
		Dirty:    dirty,
	}, nil
}
