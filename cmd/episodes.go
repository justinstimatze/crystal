package cmd

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/crystal/internal/episode"
)

// EpisodesCmd ranks recurring human-started workflows by what they cost on
// every axis crystal optimizes, and measures a replacement before and after.
//
// This is crystal's top-down discovery: the unit is the episode (a prompt and
// the work it set off), grouped by declared recurrence (slash command or
// plugin prompt), and the axes are tokens, peak context, wall time, idle time
// after the episode, and human turns. Deterministic and local: it prints
// labels and numbers, never prompt text.
type EpisodesCmd struct {
	Home      []string  `help:"Home dirs to scan (transcripts at <home>/.claude/projects/*/*.jsonl). Repeatable." required:""`
	Days      int       `help:"Only transcripts modified in the last N days." default:"14"`
	Label     string    `help:"Only episodes with this label (e.g. /loop or plugin:<tag>)."`
	Split     time.Time `help:"With --label: compare episodes that started before this time against those after it (RFC3339)." format:"2006-01-02T15:04:05Z07:00"`
	BySession bool      `name:"by-session" help:"With --split: an episode counts as after only if its whole session started after the split (for changes that load at session start)."`
	Top       int       `help:"Rows to print." default:"20"`
	MinN      int       `help:"A label needs at least this many episodes to be ranked." default:"5"`
	Project   []string  `help:"Only transcripts whose project dir contains one of these tokens. Repeatable; use it to pick the sessions that actually loaded a change."`
	Behave    int       `help:"Relabel free-text episodes by their K most distinctive behaviour tokens (tools, MCP servers, CLI verbs, file kinds), so undeclared recurrence ranks too. 0 = off." default:"0"`
	MaxDF     float64   `help:"With --behave: ignore behaviour tokens present in more than this fraction of episodes." default:"0.3"`
	Repeat    int       `help:"An opening read counts as fixed-target when at least this many episodes of the label share its normalized input." default:"3"`
}

// Run walks transcripts and prints the ranking or the before/after table.
func (c *EpisodesCmd) Run() error {
	cut := time.Now().Add(-time.Duration(c.Days) * 24 * time.Hour)
	var all []episode.Episode
	for _, home := range c.Home {
		root := filepath.Join(home, ".claude", "projects")
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "subagents" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".jsonl") || !matchesAny(filepath.Dir(p), c.Project) {
				return nil
			}
			if fi, err := d.Info(); err != nil || fi.ModTime().Before(cut) {
				return nil
			}
			eps, err := episode.ReadFile(p)
			if err != nil {
				fmt.Fprintf(os.Stderr, "episodes: %s: %v\n", filepath.Base(p), err)
			}
			// The project is the folder under projects/, also for a file
			// nested in a session's own folder.
			if rel, err := filepath.Rel(root, p); err == nil {
				proj, _, _ := strings.Cut(rel, string(filepath.Separator))
				for i := range eps {
					eps[i].Project = proj
				}
			}
			all = append(all, eps...)
			return nil
		})
	}
	all = dropCopies(all)
	var total int64
	for _, e := range all {
		total += e.Tokens
	}
	if c.Behave > 0 {
		sigs := episode.Signatures(all, c.Behave, c.MaxDF)
		for i := range all {
			if all[i].Label == "free" {
				all[i].Label = sigs[i]
			}
		}
	}
	fmt.Printf("%d episodes, %.2fB input tokens, last %d days\n\n", len(all), float64(total)/1e9, c.Days)
	if c.Label != "" {
		var sel []episode.Episode
		for _, e := range all {
			if e.Label == c.Label {
				sel = append(sel, e)
			}
		}
		if c.Split.IsZero() {
			printEpisodeRows([]episodeRow{summarizeEpisodes(c.Label, sel, total, c.Repeat)})
			return nil
		}
		var before, after []episode.Episode
		for _, e := range sel {
			at := e.Start
			if c.BySession {
				at = e.SessionStart
			}
			if at.Before(c.Split) {
				before = append(before, e)
			} else {
				after = append(after, e)
			}
		}
		printEpisodeRows([]episodeRow{summarizeEpisodes("before", before, total, c.Repeat), summarizeEpisodes("after", after, total, c.Repeat)})
		return nil
	}
	groups := map[string][]episode.Episode{}
	for _, e := range all {
		groups[e.Label] = append(groups[e.Label], e)
	}
	var rows []episodeRow
	for l, g := range groups {
		if len(g) >= c.MinN {
			rows = append(rows, summarizeEpisodes(l, g, total, c.Repeat))
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].Share > rows[j].Share || (rows[i].Share == rows[j].Share && rows[i].Label < rows[j].Label)
	})
	if len(rows) > c.Top {
		rows = rows[:c.Top]
	}
	printEpisodeRows(rows)
	return nil
}

// dropCopies keeps one of each episode. The same turns can sit in more than
// one file: a session's remote-control folder repeats the session, and a
// forked session repeats its parent under a new session id. Both keep the
// prompt's ID. Start time won't do as a key, since two sessions can be
// prompted in the same millisecond. The fullest copy wins, because a copy can
// stop partway through an episode. Copies are not merged: if a fork and its
// parent each carry the same episode on, the shorter side's own calls are lost.
func dropCopies(eps []episode.Episode) []episode.Episode {
	at := map[string]int{}
	var out []episode.Episode
	for _, e := range eps {
		i, ok := at[e.ID]
		switch {
		case e.ID == "" || !ok:
			at[e.ID] = len(out)
			out = append(out, e)
		case compareCopies(e, out[i]) > 0:
			out[i] = e
		}
	}
	return out
}

// compareCopies is positive when a is the copy to keep. The last two fields
// only settle a full tie, so the choice never depends on file order.
func compareCopies(a, b episode.Episode) int {
	return cmp.Or(
		cmp.Compare(a.Tokens, b.Tokens),
		cmp.Compare(a.HumanTurns, b.HumanTurns),
		a.End.Compare(b.End),
		cmp.Compare(min(a.IdleAfter, 0), min(b.IdleAfter, 0)), // -1 when nothing followed
		cmp.Compare(b.Project, a.Project),
		cmp.Compare(b.Session, a.Session),
	)
}

type episodeRow struct {
	Label                     string
	N, Projects               int
	Share                     float64
	TokM, PeakK, WallM, Turns float64
	IdleM                     float64 // median idle after, over episodes something followed
	IdleLong                  float64 // fraction of followed episodes idle > 5 min
	Open                      float64 // fraction whose opening read had a target known before the turn
	OpenTokM                  float64 // summed input of the calls that issued those reads, millions
	Top                       []string
}

func summarizeEpisodes(label string, g []episode.Episode, total int64, repeat int) episodeRow {
	r := episodeRow{Label: label, N: len(g)}
	if len(g) == 0 {
		return r
	}
	r.Open, r.OpenTokM = openingReads(g, repeat)
	proj := map[string]bool{}
	var tok, peak, wall, turns, idle []float64
	var sum int64
	beh := map[string]int{}
	long := 0
	for _, e := range g {
		proj[e.Project] = true
		sum += e.Tokens
		tok = append(tok, float64(e.Tokens))
		peak = append(peak, float64(e.PeakCtx))
		wall = append(wall, e.Wall())
		turns = append(turns, float64(e.HumanTurns))
		if e.IdleAfter >= 0 {
			idle = append(idle, e.IdleAfter)
			if e.IdleAfter > 300 {
				long++
			}
		}
		seen := map[string]bool{}
		for _, b := range e.Behaviour {
			if !seen[b] {
				seen[b] = true
				beh[b]++
			}
		}
	}
	r.Projects = len(proj)
	r.Share = float64(sum) / float64(max(total, 1))
	r.TokM = medianF(tok) / 1e6
	r.PeakK = medianF(peak) / 1e3
	r.WallM = medianF(wall) / 60
	r.Turns = medianF(turns)
	if len(idle) > 0 {
		r.IdleM = medianF(idle) / 60
		r.IdleLong = float64(long) / float64(len(idle))
	}
	type kv struct {
		k string
		n int
	}
	var kvs []kv
	for k, n := range beh {
		kvs = append(kvs, kv{k, n})
	}
	sort.Slice(kvs, func(i, j int) bool { return kvs[i].n > kvs[j].n || (kvs[i].n == kvs[j].n && kvs[i].k < kvs[j].k) })
	for i := 0; i < len(kvs) && i < 5; i++ {
		r.Top = append(r.Top, fmt.Sprintf("%s %d%%", kvs[i].k, kvs[i].n*100/len(g)))
	}
	return r
}

// openingReads returns the fraction of g whose opening read was
// prefetchable and the summed input, in millions, of the calls that issued them.
func openingReads(g []episode.Episode, repeat int) (float64, float64) {
	keys := map[string]int{}
	for _, e := range g {
		if e.OpenKey != "" {
			keys[e.OpenKey]++
		}
	}
	n, tok := 0, 0.0
	for _, e := range g {
		if e.Prefetchable(keys, repeat) {
			n++
			tok += float64(e.OpenTok) / 1e6
		}
	}
	return float64(n) / float64(max(len(g), 1)), tok
}

func medianF(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

func printEpisodeRows(rows []episodeRow) {
	fmt.Printf("%-44s %6s %5s %5s %7s %7s %7s %5s %7s %6s %6s %8s\n", "label", "share", "n", "proj", "tok(M)", "peak(k)", "wall(m)", "turns", "idle(m)", "idle>5", "pre", "preTok(M)")
	for _, r := range rows {
		fmt.Printf("%-44s %5.1f%% %5d %5d %7.1f %7.0f %7.1f %5.0f %7.1f %5.0f%% %5.0f%% %8.1f\n", r.Label, r.Share*100, r.N, r.Projects,
			r.TokM, r.PeakK, r.WallM, r.Turns, r.IdleM, r.IdleLong*100, r.Open*100, r.OpenTokM)
		if len(r.Top) > 0 {
			fmt.Printf("    %s\n", strings.Join(r.Top, " · "))
		}
	}
}

// matchesAny reports whether dir contains any token; an empty list matches everything.
func matchesAny(dir string, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	for _, t := range tokens {
		if strings.Contains(dir, t) {
			return true
		}
	}
	return false
}
