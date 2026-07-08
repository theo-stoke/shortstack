package main

import (
	"testing"
)

// main(trunk) ← mid ← leaf, plus a sibling stack "side" off main and an
// orphan that must be excluded. mid is submitted & clean; leaf needs restack
// (stale parent rev) and submit.
const fixture = `{
  "branches": [
    ["main", {"children": ["mid", "side"], "branchRevision": "aaa", "validationResult": "TRUNK"}],
    ["mid", {"children": ["leaf"], "branchRevision": "bbb", "parentBranchName": "main", "parentBranchRevision": "aaa",
             "validationResult": "VALID", "lastSubmittedVersion": {"headSha": "bbb"}}],
    ["leaf", {"children": [], "branchRevision": "ccc", "parentBranchName": "mid", "parentBranchRevision": "stale",
              "validationResult": "VALID"}],
    ["side", {"children": [], "branchRevision": "eee", "parentBranchName": "main", "parentBranchRevision": "aaa",
              "validationResult": "VALID", "lastSubmittedVersion": {"headSha": "eee"}}],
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

	rows := displayOrder(branches, trunk, map[string]refMeta{})

	wantNames := []string{"leaf", "mid", "side", "main"}
	wantRails := []string{"○", "○", "│ ○", "○─╯"}
	if len(rows) != len(wantNames) {
		t.Fatalf("got %d rows, want %d (orphan excluded)", len(rows), len(wantNames))
	}
	for i := range rows {
		if rows[i].Name != wantNames[i] {
			t.Errorf("row %d = %q, want %q (leaves first, trunk last)", i, rows[i].Name, wantNames[i])
		}
		if rows[i].Rail != wantRails[i] {
			t.Errorf("rail[%s] = %q, want %q", rows[i].Name, rows[i].Rail, wantRails[i])
		}
	}

	leaf, mid, side, main := rows[0], rows[1], rows[2], rows[3]
	if !leaf.NeedsRestack || !leaf.NeedsSubmit {
		t.Errorf("leaf: restack=%v submit=%v, want both true", leaf.NeedsRestack, leaf.NeedsSubmit)
	}
	if mid.NeedsRestack || mid.NeedsSubmit {
		t.Errorf("mid: restack=%v submit=%v, want both false", mid.NeedsRestack, mid.NeedsSubmit)
	}
	if side.Col != 1 {
		t.Errorf("side.Col = %d, want 1 (forked sibling stack)", side.Col)
	}
	if !main.IsTrunk || main.Col != 0 || main.NeedsRestack || main.NeedsSubmit {
		t.Errorf("trunk flags wrong: %+v", main)
	}
}
