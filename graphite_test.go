package main

import (
	"testing"
)

// main(trunk) ← mid ← {leaf, leaf2} (a mid-stack fork), plus a STALE sibling
// stack "side" off main (parent rev doesn't match main's) and an orphan that
// must be excluded. mid is submitted & clean; leaf needs restack and submit.
const fixture = `{
  "branches": [
    ["main", {"children": ["mid", "side"], "branchRevision": "aaa", "validationResult": "TRUNK"}],
    ["mid", {"children": ["leaf", "leaf2"], "branchRevision": "bbb", "parentBranchName": "main", "parentBranchRevision": "aaa",
             "validationResult": "VALID", "lastSubmittedVersion": {"headSha": "bbb"}}],
    ["leaf", {"children": [], "branchRevision": "ccc", "parentBranchName": "mid", "parentBranchRevision": "stale",
              "validationResult": "VALID"}],
    ["leaf2", {"children": [], "branchRevision": "fff", "parentBranchName": "mid", "parentBranchRevision": "bbb",
               "validationResult": "VALID"}],
    ["side", {"children": [], "branchRevision": "eee", "parentBranchName": "main", "parentBranchRevision": "old",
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

	wantNames := []string{"leaf", "leaf2", "mid", "side", "main"}
	// clean branches sit on the trunk rail (col 0); leaf's rail is dotted
	// (stale base); side is stale, so it hangs offset on a dotted rail
	wantRails := []string{"○   ", "┆ ○ ", "○─╯ ", "│ ○ ", "○─╯ "}
	wantBelow := []string{"┆   ", "┆ │ ", "│   ", "│ ┆ ", ""}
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
		if rows[i].RailBelow != wantBelow[i] {
			t.Errorf("railBelow[%s] = %q, want %q", rows[i].Name, rows[i].RailBelow, wantBelow[i])
		}
	}

	leaf, leaf2, mid, side, main := rows[0], rows[1], rows[2], rows[3], rows[4]
	if !leaf.NeedsRestack || !leaf.NeedsSubmit {
		t.Errorf("leaf: restack=%v submit=%v, want both true", leaf.NeedsRestack, leaf.NeedsSubmit)
	}
	if mid.NeedsRestack || mid.NeedsSubmit || mid.Col != 0 {
		t.Errorf("mid: restack=%v submit=%v col=%d, want false/false/0 (clean stack on the trunk rail)",
			mid.NeedsRestack, mid.NeedsSubmit, mid.Col)
	}
	if side.Col != 1 || !side.NeedsRestack {
		t.Errorf("side: col=%d restack=%v, want 1/true (stale stack hangs offset)", side.Col, side.NeedsRestack)
	}
	if leaf2.Col != 1 {
		t.Errorf("leaf2.Col = %d, want 1 (mid-stack fork moves right)", leaf2.Col)
	}
	if leaf.BaseRev != "stale" || leaf.TipRev != "ccc" {
		t.Errorf("leaf revs = %q..%q, want stale..ccc", leaf.BaseRev, leaf.TipRev)
	}
	if !main.IsTrunk || main.Col != 0 || main.NeedsRestack || main.NeedsSubmit {
		t.Errorf("trunk flags wrong: %+v", main)
	}
}

func TestBuildRows(t *testing.T) {
	files := []fileChange{
		{Status: "M", Path: "a/b/one.go"},
		{Status: "A", Path: "a/b/two.go"},
		{Status: "M", Path: "root.go"},
	}

	rows := buildRows(files, nil)
	if len(rows) != 4 || !rows[0].dir || rows[0].label != "a/b" ||
		rows[1].label != "one.go" || rows[2].label != "two.go" || rows[3].label != "root.go" {
		t.Fatalf("expanded rows wrong: %+v", rows)
	}

	rows = buildRows(files, map[string]bool{"a/b": true})
	if len(rows) != 2 || !rows[0].dir || rows[0].n != 2 || rows[1].label != "root.go" {
		t.Fatalf("collapsed rows wrong: %+v", rows)
	}
}
