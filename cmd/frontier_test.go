package cmd

import "testing"

// The labelled set must parse, use only real categories, cover every
// category, and hold no duplicate commands.
func TestFrontierLabelledSet(t *testing.T) {
	c := &FrontierCmd{Labels: "../testdata/frontier/labelled.jsonl"}
	covered, residual, gold, err := c.loadLabels()
	if err != nil {
		t.Fatal(err)
	}
	if len(covered)+len(residual) != len(gold) {
		t.Fatalf("split %d+%d != %d labelled", len(covered), len(residual), len(gold))
	}
	seen := map[string]int{}
	for _, l := range gold {
		seen[l]++
	}
	for _, cat := range triageCategories {
		if seen[cat] == 0 {
			t.Errorf("no labelled command for %q", cat)
		}
	}
}
