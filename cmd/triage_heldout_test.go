package cmd

import (
	"os"
	"testing"
)

// TestDetClassifyHeldOutHomeDir measures detClassify's coverage on a real
// command corpus it was never tuned against. SLICE_FINDINGS.md's g=0.77 was
// measured on the author's own Go/gh-heavy command distribution, and
// PANEL_FINDINGS.md flagged that number as in-sample. Point
// CRYSTAL_HELDOUT_HOME at a home directory whose Claude Code transcripts
// detClassify was never tuned on; the test skips when it is unset.
//
// No pass/fail threshold on purpose: measure the real number first and let
// that decide what, if anything, gets asserted. With -v it logs uncovered
// commands verbatim, so keep that output local.
func TestDetClassifyHeldOutHomeDir(t *testing.T) {
	home := os.Getenv("CRYSTAL_HELDOUT_HOME")
	if home == "" {
		t.Skip("CRYSTAL_HELDOUT_HOME not set")
	}
	cmds, src, err := loadBashCommands("", []string{home})
	if err != nil {
		t.Fatalf("loadBashCommands: %v", err)
	}
	if len(cmds) == 0 {
		t.Fatalf("no Bash commands found under %s — nothing to measure", src)
	}

	covered := 0
	byCat := map[string]int{}
	var residualSamples []string
	for _, cmd := range cmds {
		cat := detClassify(cmd)
		if cat == "" {
			if len(residualSamples) < 25 {
				residualSamples = append(residualSamples, cmd)
			}
			continue
		}
		covered++
		byCat[cat]++
	}

	n := len(cmds)
	t.Logf("held-out corpus: %d unique Bash commands", n)
	t.Logf("detClassify coverage (g): %d/%d = %.2f", covered, n, float64(covered)/float64(n))
	for cat, c := range byCat {
		t.Logf("  covered category %-15s %d", cat, c)
	}
	t.Logf("uncovered residual: %d/%d = %.2f — first %d examples:", n-covered, n, float64(n-covered)/float64(n), len(residualSamples))
	for _, s := range residualSamples {
		t.Logf("    %.80q", s)
	}
}
