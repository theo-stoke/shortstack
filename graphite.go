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

// Branch is one row in the stack view, in display order (leaves first, trunk last).
type Branch struct {
	Name         string
	Depth        int // hops from trunk; trunk = 0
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
// deepest branch of each stack renders on top and trunk renders last —
// matching the Graphite sidebar.
func displayOrder(branches map[string]branchInfo, trunk string, times map[string]time.Time) []Branch {
	var out []Branch
	seen := map[string]bool{} // guard against cycles in a corrupt cache
	var walk func(name string, depth int)
	walk = func(name string, depth int) {
		if seen[name] {
			return
		}
		seen[name] = true
		info := branches[name]
		for _, child := range info.Children {
			ci, ok := branches[child]
			if ok && ci.ValidationResult == "VALID" {
				walk(child, depth+1)
			}
		}
		b := Branch{Name: name, Depth: depth, IsTrunk: depth == 0, Time: times[name]}
		if !b.IsTrunk {
			if parent, ok := branches[info.ParentBranchName]; ok {
				b.NeedsRestack = info.ParentBranchRevision != parent.BranchRevision
			}
			b.Submitted = info.LastSubmittedVersion != nil
			b.NeedsSubmit = !b.Submitted || info.LastSubmittedVersion.HeadSha != info.BranchRevision
		}
		out = append(out, b)
	}
	walk(trunk, 0)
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

	times := map[string]time.Time{}
	if refs, err := git(dir, "for-each-ref", "refs/heads", "--format=%(refname:short)|%(committerdate:unix)"); err == nil {
		for _, line := range strings.Split(refs, "\n") {
			name, ts, ok := strings.Cut(line, "|")
			if ok {
				if unix, err := strconv.ParseInt(ts, 10, 64); err == nil {
					times[name] = time.Unix(unix, 0)
				}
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
		Branches: displayOrder(branches, trunk, times),
		Dirty:    dirty,
	}, nil
}
