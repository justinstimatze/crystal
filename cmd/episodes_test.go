package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// epLines is one /save episode in transcript form: a prompt with the given
// uuid and time, then calls of 1M input tokens each.
func epLines(session, uuid, at string, calls int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"type":"user","uuid":%q,"sessionId":%q,"timestamp":%q,"message":{"content":"/save the plan"}}`+"\n", uuid, session, at)
	for i := range calls {
		fmt.Fprintf(&b, `{"type":"assistant","sessionId":%q,"timestamp":%q,"message":{"id":"%s-m%d","content":[],"usage":{"input_tokens":1000000,"output_tokens":1}}}`+"\n", session, at, uuid, i)
	}
	return b.String()
}

// ranking runs the ranking over files, given by path under projects/, and
// returns what it printed.
func ranking(t *testing.T, files map[string]string) string {
	t.Helper()
	home := t.TempDir()
	for name, body := range files {
		p := filepath.Join(home, ".claude", "projects", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := (&EpisodesCmd{Home: []string{home}, Days: 1, Repeat: 3, Top: 20, MinN: 1}).Run()
	os.Stdout = old
	_ = w.Close()
	out, err := io.ReadAll(r)
	if err != nil || runErr != nil {
		t.Fatal(err, runErr)
	}
	return string(out)
}

// rankingRow returns the fields of the /save row of the ranking over files.
func rankingRow(t *testing.T, files map[string]string) []string {
	t.Helper()
	out := ranking(t, files)
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "/save ") {
			return strings.Fields(l)
		}
	}
	t.Fatalf("no /save row in:\n%s", out)
	return nil
}

// The ranking counts an episode once however many files repeat it, and never
// folds two different episodes together.
func TestEpisodesRankingCountsCopiesOnce(t *testing.T) {
	const t1, t2, t3 = "2026-01-01T00:00:00.123Z", "2026-01-01T01:00:00.456Z", "2026-01-01T02:00:00.789Z"
	parent := epLines("s", "u1", t1, 2) + epLines("s", "u2", t2, 2)
	cases := []struct {
		name         string
		files        map[string]string
		n, proj, tok string // tok is the median episode in millions
	}{
		{"remote-control copy", map[string]string{
			"p/s.jsonl":                  parent,
			"p/s/remote-control/s.jsonl": parent,
		}, "2", "1", "2.0"},
		{"copy that stops partway", map[string]string{
			"p/s.jsonl":                  parent,
			"p/s/remote-control/s.jsonl": epLines("s", "u1", t1, 2) + epLines("s", "u2", t2, 1),
		}, "2", "1", "2.0"},
		{"fork under a new session id", map[string]string{
			"p/s.jsonl": parent,
			"p/f.jsonl": strings.ReplaceAll(parent, `"sessionId":"s"`, `"sessionId":"f"`) + epLines("f", "u3", t3, 2),
		}, "3", "1", "2.0"},
		{"two sessions prompted in the same millisecond", map[string]string{
			"p/s.jsonl": epLines("s", "u1", t1, 2),
			"q/r.jsonl": epLines("r", "u9", t1, 2),
		}, "2", "2", "2.0"},
		{"transcripts without prompt ids", map[string]string{
			"p/s.jsonl": epLines("s", "", t1, 2),
			"q/r.jsonl": epLines("r", "", t2, 2),
		}, "2", "2", "2.0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// label, share, n, proj, tok(M)
			row := rankingRow(t, c.files)
			if row[2] != c.n || row[3] != c.proj || row[4] != c.tok {
				t.Errorf("n %s, projects %s, median tok(M) %s; want %s, %s, %s", row[2], row[3], row[4], c.n, c.proj, c.tok)
			}
		})
	}
}

// Labels with the same share print in the same order every run.
func TestEpisodesRankingOrdersTiedRows(t *testing.T) {
	var body strings.Builder
	var want []string
	for i := range 8 {
		label := fmt.Sprintf("/w%d", i)
		want = append(want, label)
		body.WriteString(strings.Replace(epLines("s", fmt.Sprintf("u%d", i), "2026-01-01T00:00:00Z", 1), "/save", label, 1))
	}
	var got []string
	for _, l := range strings.Split(ranking(t, map[string]string{"p/s.jsonl": body.String()}), "\n") {
		if strings.HasPrefix(l, "/w") {
			got = append(got, strings.Fields(l)[0])
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("tied rows printed as %v, want %v", got, want)
	}
}

// Which copy is kept does not depend on the order files are read in: with
// equal tokens, the copy that shows what came next wins.
func TestEpisodesTiedCopiesIgnoreFileOrder(t *testing.T) {
	const t1, t2 = "2026-01-01T00:00:00Z", "2026-01-01T00:30:00Z"
	stops := epLines("s", "u1", t1, 2)
	goesOn := stops + strings.Replace(epLines("s", "u2", t2, 1), "/save", "/other", 1)
	for _, files := range []map[string]string{
		{"p/a.jsonl": stops, "p/b.jsonl": goesOn},
		{"p/a.jsonl": goesOn, "p/b.jsonl": stops},
	} {
		if row := rankingRow(t, files); row[2] != "1" || row[8] != "30.0" {
			t.Errorf("n %s, idle(m) %s; want 1, 30.0", row[2], row[8])
		}
	}
}
