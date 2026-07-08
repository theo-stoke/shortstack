package main

import (
	"testing"
	"time"
)

// main(trunk) ← mid ← leaf, plus an orphan that must be excluded.
// mid is submitted & clean; leaf needs restack (stale parent rev) and submit.
const fixture = `{
  "branches": [
    ["main", {"children": ["mid"], "branchRevision": "aaa", "validationResult": "TRUNK"}],
    ["mid", {"children": ["leaf"], "branchRevision": "bbb", "parentBranchName": "main", "parentBranchRevision": "aaa",
             "validationResult": "VALID", "lastSubmittedVersion": {"headSha": "bbb"}}],
    ["leaf", {"children": [], "branchRevision": "ccc", "parentBranchName": "mid", "parentBranchRevision": "stale",
              "validationResult": "VALID"}],
    ["orphan", {"children": [], "branchRevision": "ddd", "validationResult": "BAD_PARENT_NAME"}]
  ]
}`

func TestDisplayOrder(t *testing.T) {
	branches, trunk, err := parseCache([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	if trunk != "main" {
		t.Fatalf("trunk = %q, want main", trunk)
	}

	rows := displayOrder(branches, trunk, map[string]time.Time{})
	names := make([]string, len(rows))
	for i, r := range rows {
		names[i] = r.Name
	}
	want := []string{"leaf", "mid", "main"}
	if len(names) != 3 || names[0] != want[0] || names[1] != want[1] || names[2] != want[2] {
		t.Fatalf("order = %v, want %v (orphan excluded, leaves first, trunk last)", names, want)
	}

	leaf, mid, main := rows[0], rows[1], rows[2]
	if !leaf.NeedsRestack || !leaf.NeedsSubmit {
		t.Errorf("leaf: restack=%v submit=%v, want both true", leaf.NeedsRestack, leaf.NeedsSubmit)
	}
	if mid.NeedsRestack || mid.NeedsSubmit {
		t.Errorf("mid: restack=%v submit=%v, want both false", mid.NeedsRestack, mid.NeedsSubmit)
	}
	if !main.IsTrunk || main.NeedsRestack || main.NeedsSubmit {
		t.Errorf("trunk flags wrong: %+v", main)
	}
}
