package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/crystal/internal/llm"
	"github.com/justinstimatze/crystal/internal/oaichat"
)

// FrontierCmd measures one DECIDE node across every candidate execution cell
// (executor × placement) and prints the objective vector per cell, the Pareto
// set, and the ordered lane list a policy would pick. See docs/OPTIMIZER.md.
//
// The node: categorize a real Bash command into a closed set (triage's
// categories). Two instance pools:
//
//   - covered: commands detClassify labels. The label is the rule's output, so
//     scores here mean "agrees with the rule" (exact, free, biased to easy cases).
//   - residual: commands the rule can't label. No ground truth exists; scores
//     here mean "agrees with the reference cell" (Opus by default) and are
//     reported under that name, never as accuracy.
//
// Leaves policy: real transcript commands carry data class "transcript", which
// may go to cells whose leaves ≤ "vendor-session" (this machine, an endpoint
// you operate, or Anthropic, which already receives these sessions). Third-
// party gateways are listed and excluded unless --data-class=public.
type FrontierCmd struct {
	Home         []string `help:"Scan these home dirs' live transcripts (first run only; the snapshot freezes them)."`
	Snapshot     string   `help:"Frozen command list (JSON). Read if it exists, written from --home otherwise. Freezes the live corpus so reruns measure the same inputs. Required unless --labels is set."`
	Labels       string   `help:"Hand-labelled command set (JSONL: cmd, label). Scores every cell against these labels instead of against the rule; no sampling. See docs/TRIAGE_CATEGORIES.md."`
	Define       bool     `help:"Send the written category definitions (docs/TRIAGE_CATEGORIES.md) to model cells with each command."`
	Covered      int      `help:"Covered-pool sample size." default:"40"`
	Residual     int      `help:"Residual-pool sample size." default:"30"`
	Seed         int64    `help:"Sampling seed." default:"1"`
	Cells        string   `help:"Comma-separated cells to run." default:"rule,haiku,sonnet,opus,modal,gateway"`
	Reference    string   `help:"Cell whose answers are the residual pool's reference." default:"opus"`
	DataClass    string   `help:"Data class of the instances: transcript or public." default:"transcript" enum:"transcript,public"`
	Bar          float64  `help:"Minimum quality for a cell to enter the lane list: label accuracy with --labels, covered-pool agreement with the rule otherwise." default:"0.9"`
	ModalUSDHour float64  `help:"Modal GPU $/hour for pricing the modal cell (from your bill; 0 = unpriced)." default:"0"`
	CacheDir     string   `help:"Disk cache dir for LLM calls." default:".crystal-cache"`
	JSON         bool     `help:"Emit rows as JSON."`
	Dump         string   `help:"Write per-instance answers (pool, command, rule label, each cell's label) as JSONL to this path, mode 0600. Holds transcript commands: keep it in a scratch dir."`
}

// leaves ranks where a payload goes; lower = stays closer to home.
var leavesRank = map[string]int{"none": 0, "owned-cloud": 1, "vendor-session": 2, "third-party": 3}

var dataClassMax = map[string]int{"transcript": 2, "public": 3}

// Anthropic list prices, $ per million tokens (input, output), from the
// claude-api skill's model table.
var anthropicPrice = map[string][2]float64{
	llm.ModelOpus:   {5, 25},
	llm.ModelSonnet: {3, 15},
	llm.ModelHaiku:  {1, 5},
}

type frontierCell struct {
	Name      string `json:"name"`
	Executor  string `json:"executor"`
	Placement string `json:"placement"`
	Leaves    string `json:"leaves"`
	run       func(ctx context.Context, cmd string) (cellAnswer, error)
}

type cellAnswer struct {
	label   string
	latency int64
	usd     float64 // -1 = unpriced
	abstain bool
}

// FrontierRow is one cell's measured objective vector.
type FrontierRow struct {
	Cell          string  `json:"cell"`
	Executor      string  `json:"executor"`
	Placement     string  `json:"placement"`
	Leaves        string  `json:"leaves"`
	Allowed       bool    `json:"allowed"`
	Up            bool    `json:"up"`
	Note          string  `json:"note,omitempty"`
	CoveredN      int     `json:"covered_n"`
	CoveredAgree  float64 `json:"covered_agree_rule"`
	ResidualN     int     `json:"residual_n"`
	ResidualAgree float64 `json:"residual_agree_reference"`
	Abstain       float64 `json:"abstain_rate"`
	Invalid       float64 `json:"invalid_rate"`
	P50MS         int64   `json:"p50_ms"`
	P95MS         int64   `json:"p95_ms"`
	USDPer1k      float64 `json:"usd_per_1k_calls"` // -1 = unpriced
	LabelN        int     `json:"label_n,omitempty"`
	LabelAcc      float64 `json:"label_acc,omitempty"`            // correct / all labelled; abstain counts wrong
	LabelAccFires float64 `json:"label_acc_rule_fires,omitempty"` // on commands the rule labels
	LabelAccAbst  float64 `json:"label_acc_rule_abstains,omitempty"`
	Quality       float64 `json:"quality"` // LabelAcc with --labels, CoveredAgree otherwise
	Pareto        bool    `json:"pareto"`
}

const frontierSys = "Classify this shell command into EXACTLY ONE category. Reply with only the category word: "

// frontierDefs mirrors docs/TRIAGE_CATEGORIES.md; keep the two in step.
const frontierDefs = `

Definitions:
- network: makes a network request: a git remote (push, pull, fetch, clone, ls-remote), gh, HTTP clients, ssh/scp/rsync to a host, DNS and reachability probes. Localhost counts.
- install: adds, removes or updates dependencies or tools: package managers, go install, go get, go mod tidy, and a downloaded script piped into a shell.
- file-edit: creates, changes, moves or deletes files or directories: sed -i, mv, cp, rm, mkdir, touch, chmod, ln, patch, formatters that rewrite in place, find -delete, and literal text redirected into a file.
- git: a local git operation that does not contact a remote: status, diff, log, add, commit, branch, checkout, rebase, stash, remote -v, worktree.
- build/test: compiles, tests, lints, type-checks, or runs the project's own program: go build/test/vet/run, make, cargo, pytest, npm test, npm run, tsc, linters, docker build, ./bin/...
- search/inspect: reads state without changing it: rg, grep, find (without -delete), ls, cat, head, tail, sed -n, awk that prints, wc, jq, diff, stat, ps, df, du, which, go doc.
- other: anything else: process and session control (kill, sleep, tmux, source, export), printing literal text, one-off interpreter snippets, service managers, docker compose up.
- nav: changes directory and does nothing else (cd, pushd, popd).

Compound commands: split on &&, || and ;, label each part, and answer with the part ranking highest in: network > install > file-edit > git > build/test > search/inspect > other > nav. A pipe is one part, labelled by its first command, except that a download piped into sh or bash is install. Wrappers (sudo, env, VAR=x, time, timeout, until/while loops) take the category of the command they wrap.`

func (c *FrontierCmd) system() string {
	s := frontierSys + strings.Join(triageCategories, ", ") + "."
	if c.Define {
		s += frontierDefs
	}
	return s
}

type labelled struct {
	Cmd   string `json:"cmd"`
	Label string `json:"label"`
	Why   string `json:"why,omitempty"`
}

// loadLabels reads the hand-labelled set and splits it by whether the rule
// fires, so the rule-agreement columns stay comparable with transcript runs.
func (c *FrontierCmd) loadLabels() (covered, residual []string, gold map[string]string, err error) {
	b, err := os.ReadFile(c.Labels)
	if err != nil {
		return nil, nil, nil, err
	}
	gold = map[string]string{}
	for i, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var l labelled
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			return nil, nil, nil, fmt.Errorf("%s:%d: %w", c.Labels, i+1, err)
		}
		if !validCategory(l.Label) {
			return nil, nil, nil, fmt.Errorf("%s:%d: label %q is not a category", c.Labels, i+1, l.Label)
		}
		if _, dup := gold[l.Cmd]; dup {
			return nil, nil, nil, fmt.Errorf("%s:%d: duplicate command", c.Labels, i+1)
		}
		gold[l.Cmd] = l.Label
		if detClassify(l.Cmd) != "" {
			covered = append(covered, l.Cmd)
		} else {
			residual = append(residual, l.Cmd)
		}
	}
	return covered, residual, gold, nil
}

func (c *FrontierCmd) Run() error {
	var covered, residual []string
	var gold map[string]string
	nCmds := 0
	if c.Labels != "" {
		var err error
		if covered, residual, gold, err = c.loadLabels(); err != nil {
			return usageError{err}
		}
		nCmds = len(gold)
	} else {
		if c.Snapshot == "" {
			return usageError{fmt.Errorf("one of --snapshot or --labels is required")}
		}
		cmds, err := c.loadSnapshot()
		if err != nil {
			return usageError{err}
		}
		nCmds = len(cmds)
		covered, residual = c.sample(cmds)
	}
	cells, err := c.buildCells()
	if err != nil {
		return usageError{err}
	}
	ctx := context.Background()

	answers := map[string]map[string]cellAnswer{} // cell → cmd → answer
	var rows []FrontierRow
	for _, cell := range cells {
		row := FrontierRow{Cell: cell.Name, Executor: cell.Executor, Placement: cell.Placement, Leaves: cell.Leaves}
		row.Allowed = leavesRank[cell.Leaves] <= dataClassMax[c.DataClass]
		if !row.Allowed {
			row.Note = "excluded: leaves " + cell.Leaves + " > data class " + c.DataClass
			rows = append(rows, row)
			continue
		}
		got, up, note := c.runCell(ctx, cell, append(append([]string{}, covered...), residual...))
		row.Up, row.Note = up, note
		answers[cell.Name] = got
		rows = append(rows, row)
	}
	rows = c.addCascades(rows, cells, answers)

	ref := answers[c.Reference]
	for i := range rows {
		r := &rows[i]
		got := answers[r.Cell]
		if got == nil {
			continue
		}
		c.score(r, got, covered, residual, ref)
		c.scoreLabels(r, got, covered, residual, gold)
	}
	markPareto(rows)

	if c.Dump != "" {
		if err := c.dump(answers, covered, residual, gold); err != nil {
			return err
		}
	}
	if c.JSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	c.print(rows, nCmds, len(covered), len(residual), gold != nil)
	return nil
}

func (c *FrontierCmd) loadSnapshot() ([]string, error) {
	if b, err := os.ReadFile(c.Snapshot); err == nil {
		var cmds []string
		if err := json.Unmarshal(b, &cmds); err != nil {
			return nil, fmt.Errorf("snapshot %s: %w", c.Snapshot, err)
		}
		return cmds, nil
	}
	if len(c.Home) == 0 {
		return nil, fmt.Errorf("snapshot %s missing and no --home to build it from", c.Snapshot)
	}
	cmds, _, err := loadBashCommands("", c.Home)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(cmds)
	if err := os.WriteFile(c.Snapshot, b, 0o600); err != nil {
		return nil, err
	}
	return cmds, nil
}

// sample draws the covered pool stratified by rule category (so `other`-heavy
// or search-heavy corpora don't swamp it) and the residual pool uniformly.
// Commands over 400 chars are skipped: they are scripts, a different node.
func (c *FrontierCmd) sample(cmds []string) (covered, residual []string) {
	rng := rand.New(rand.NewSource(c.Seed))
	byCat := map[string][]string{}
	var res []string
	for _, cmd := range cmds {
		if len(cmd) > 400 {
			continue
		}
		if cat := detClassify(cmd); cat != "" {
			byCat[cat] = append(byCat[cat], cmd)
		} else {
			res = append(res, cmd)
		}
	}
	var cats []string
	for k := range byCat {
		cats = append(cats, k)
	}
	sort.Strings(cats)
	for _, k := range cats {
		rng.Shuffle(len(byCat[k]), func(i, j int) { byCat[k][i], byCat[k][j] = byCat[k][j], byCat[k][i] })
	}
	for i := 0; len(covered) < c.Covered; i++ {
		took := false
		for _, k := range cats {
			if i < len(byCat[k]) && len(covered) < c.Covered {
				covered = append(covered, byCat[k][i])
				took = true
			}
		}
		if !took {
			break
		}
	}
	rng.Shuffle(len(res), func(i, j int) { res[i], res[j] = res[j], res[i] })
	if len(res) > c.Residual {
		res = res[:c.Residual]
	}
	return covered, res
}

func (c *FrontierCmd) buildCells() ([]frontierCell, error) {
	want := map[string]bool{}
	for _, n := range strings.Split(c.Cells, ",") {
		want[strings.TrimSpace(n)] = true
	}
	var cells []frontierCell
	if want["rule"] {
		cells = append(cells, frontierCell{Name: "rule", Executor: "deterministic", Placement: "this machine", Leaves: "none",
			run: func(_ context.Context, cmd string) (cellAnswer, error) {
				t := time.Now()
				l := detClassify(cmd)
				return cellAnswer{label: l, abstain: l == "", latency: time.Since(t).Milliseconds(), usd: 0}, nil
			}})
	}
	var ac *llm.Client
	for _, m := range []struct{ name, model string }{{"haiku", llm.ModelHaiku}, {"sonnet", llm.ModelSonnet}, {"opus", llm.ModelOpus}} {
		if !want[m.name] {
			continue
		}
		if ac == nil {
			var err error
			if ac, err = llm.New(c.CacheDir); err != nil {
				return nil, err
			}
		}
		model, client := m.model, ac
		cells = append(cells, frontierCell{Name: m.name, Executor: "LLM " + model, Placement: "Anthropic API", Leaves: "vendor-session",
			run: func(ctx context.Context, cmd string) (cellAnswer, error) {
				r, err := client.Classify(ctx, model, c.system(), cmd, 8)
				if err != nil {
					return cellAnswer{}, err
				}
				p := anthropicPrice[model]
				usd := (float64(r.InputTokens)*p[0] + float64(r.OutputTokens)*p[1]) / 1e6
				return cellAnswer{label: parseCategory(r.Text), latency: r.LatencyMS, usd: usd}, nil
			}})
	}
	if want["modal"] {
		url, key := os.Getenv("MODAL_VLLM_URL"), os.Getenv("MODAL_VLLM_KEY")
		cell := frontierCell{Name: "modal", Executor: "LLM open (vLLM)", Placement: "Modal (you operate)", Leaves: "owned-cloud"}
		if url != "" && key != "" {
			mc, err := oaichat.NewAt(c.CacheDir, url, key)
			if err != nil {
				return nil, err
			}
			model := os.Getenv("MODAL_VLLM_MODEL")
			if model == "" {
				model = "Qwen/Qwen2.5-7B-Instruct"
			}
			cell.Executor = "LLM " + model
			rate := c.ModalUSDHour
			cell.run = func(ctx context.Context, cmd string) (cellAnswer, error) {
				r, err := mc.Classify(ctx, model, c.system(), cmd, 8)
				if err != nil {
					return cellAnswer{}, err
				}
				usd := -1.0
				if rate > 0 {
					usd = rate * float64(r.LatencyMS) / 3.6e6 // GPU-time share; ignores idle and cold-start time
				}
				return cellAnswer{label: parseCategory(r.Text), latency: r.LatencyMS, usd: usd}, nil
			}
		}
		cells = append(cells, cell)
	}
	if want["gateway"] {
		// Any OpenAI-compatible endpoint run by someone else. Leaves = third-party,
		// so it runs only on data class "public".
		cell := frontierCell{Name: "gateway", Executor: "LLM open (gateway)", Placement: "third-party API", Leaves: "third-party"}
		model := os.Getenv("GATEWAY_MODEL")
		if gc, err := oaichat.New(c.CacheDir); err == nil && model != "" && oaichat.BaseURL() != "" {
			cell.Executor = "LLM " + model
			cell.run = func(ctx context.Context, cmd string) (cellAnswer, error) {
				r, err := gc.Classify(ctx, model, c.system(), cmd, 8)
				if err != nil {
					return cellAnswer{}, err
				}
				return cellAnswer{label: parseCategory(r.Text), latency: r.LatencyMS, usd: -1}, nil
			}
		}
		cells = append(cells, cell)
	}
	return cells, nil
}

// addCascades adds a "rule>X" row for each up model cell X: the rule answers
// where it fires and X answers the rest. That is the lane list as one cell, so
// it can be scored and Pareto-ranked against the single cells.
func (c *FrontierCmd) addCascades(rows []FrontierRow, cells []frontierCell, answers map[string]map[string]cellAnswer) []FrontierRow {
	rule := answers["rule"]
	if rule == nil {
		return rows
	}
	for _, cell := range cells {
		got := answers[cell.Name]
		if cell.Name == "rule" || got == nil {
			continue
		}
		name := "rule>" + cell.Name
		out := map[string]cellAnswer{}
		for cmd, a := range got {
			if r := rule[cmd]; !r.abstain {
				out[cmd] = r
			} else {
				out[cmd] = a
			}
		}
		answers[name] = out
		rows = append(rows, FrontierRow{Cell: name, Executor: "cascade", Placement: "rule, then " + cell.Placement, Leaves: cell.Leaves, Allowed: true, Up: true})
	}
	return rows
}

// scoreLabels scores a cell against the hand labels. Abstaining counts as
// wrong, so a cell that answers less cannot look better by skipping hard cases.
func (c *FrontierCmd) scoreLabels(r *FrontierRow, got map[string]cellAnswer, covered, residual []string, gold map[string]string) {
	r.Quality = r.CoveredAgree
	if gold == nil {
		return
	}
	acc := func(cmds []string) (int, int) {
		ok := 0
		for _, cmd := range cmds {
			if a := got[cmd]; !a.abstain && a.label == gold[cmd] {
				ok++
			}
		}
		return ok, len(cmds)
	}
	okC, nC := acc(covered)
	okR, nR := acc(residual)
	r.LabelN = nC + nR
	r.LabelAcc = frac(okC+okR, nC+nR)
	r.LabelAccFires = frac(okC, nC)
	r.LabelAccAbst = frac(okR, nR)
	r.Quality = r.LabelAcc
}

// runCell runs a cell over every instance. The first error marks the lane down
// (availability is an objective, so a down cell is a row, not a crash).
func (c *FrontierCmd) runCell(ctx context.Context, cell frontierCell, cmds []string) (map[string]cellAnswer, bool, string) {
	if cell.run == nil {
		return nil, false, "down: not configured (missing endpoint or key)"
	}
	out := map[string]cellAnswer{}
	for _, cmd := range cmds {
		a, err := cell.run(ctx, cmd)
		if err != nil {
			return nil, false, "down: " + truncate(err.Error(), 60)
		}
		out[cmd] = a
	}
	return out, true, ""
}

func (c *FrontierCmd) score(r *FrontierRow, got map[string]cellAnswer, covered, residual []string, ref map[string]cellAnswer) {
	var lats []int64
	var usd float64
	priced := true
	abstain, invalid, total := 0, 0, 0
	agree := 0
	for _, cmd := range covered {
		a := got[cmd]
		total++
		lats = append(lats, a.latency)
		if a.usd < 0 {
			priced = false
		} else {
			usd += a.usd
		}
		switch {
		case a.abstain:
			abstain++
		case !validCategory(a.label):
			invalid++
		case a.label == detClassify(cmd):
			agree++
		}
	}
	r.CoveredN = len(covered)
	r.CoveredAgree = frac(agree, len(covered))
	ragree, rn := 0, 0
	for _, cmd := range residual {
		a := got[cmd]
		total++
		lats = append(lats, a.latency)
		if a.usd < 0 {
			priced = false
		} else {
			usd += a.usd
		}
		if a.abstain {
			abstain++
			continue
		}
		if !validCategory(a.label) {
			invalid++
		}
		if ref != nil {
			if rv, ok := ref[cmd]; ok {
				rn++
				if rv.label == a.label {
					ragree++
				}
			}
		}
	}
	r.ResidualN = rn
	r.ResidualAgree = frac(ragree, rn)
	r.Abstain = frac(abstain, total)
	r.Invalid = frac(invalid, total)
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	if len(lats) > 0 {
		r.P50MS = lats[len(lats)/2]
		r.P95MS = lats[(len(lats)*95)/100]
		if (len(lats)*95)/100 >= len(lats) {
			r.P95MS = lats[len(lats)-1]
		}
	}
	r.USDPer1k = -1
	if priced && total > 0 {
		r.USDPer1k = usd / float64(total) * 1000
	}
}

// markPareto flags allowed, up cells not dominated on (covered agreement ↑,
// residual coverage ↑ = 1-abstain, p50 ↓, $ ↓). Unpriced cells compare on the
// other three only.
func markPareto(rows []FrontierRow) {
	better := func(a, b FrontierRow) bool { // a dominates b
		ge := a.Quality >= b.Quality && (1-a.Abstain) >= (1-b.Abstain) && a.P50MS <= b.P50MS
		gt := a.Quality > b.Quality || a.Abstain < b.Abstain || a.P50MS < b.P50MS
		if a.USDPer1k >= 0 && b.USDPer1k >= 0 {
			ge = ge && a.USDPer1k <= b.USDPer1k
			gt = gt || a.USDPer1k < b.USDPer1k
		}
		return ge && gt
	}
	for i := range rows {
		if !rows[i].Allowed || !rows[i].Up {
			continue
		}
		rows[i].Pareto = true
		for j := range rows {
			if i != j && rows[j].Allowed && rows[j].Up && better(rows[j], rows[i]) {
				rows[i].Pareto = false
				break
			}
		}
	}
}

func (c *FrontierCmd) print(rows []FrontierRow, nCmds, nCov, nRes int, labelled bool) {
	fmt.Printf("frontier: DECIDE node = categorize a Bash command (%d-way closed set)\n", len(triageCategories))
	if labelled {
		c.printLabelled(rows, nCmds, nCov, nRes)
		return
	}
	fmt.Printf("snapshot %s: %d unique commands; sampled covered=%d (label = rule), residual=%d (reference = %s); data class %s\n\n",
		c.Snapshot, nCmds, nCov, nRes, c.Reference, c.DataClass)
	fmt.Printf("%-9s %-15s %-15s %-8s %-8s %-8s %-7s %-7s %-8s %-8s %-10s %s\n",
		"cell", "placement", "leaves", "cov=rule", "res=ref", "abstain", "invalid", "p50ms", "p95ms", "$/1k", "pareto", "note")
	for _, r := range rows {
		if !r.Allowed || !r.Up {
			fmt.Printf("%-9s %-15s %-15s %s\n", r.Cell, truncate(r.Placement, 15), r.Leaves, r.Note)
			continue
		}
		usd := "unpriced"
		if r.USDPer1k >= 0 {
			usd = fmt.Sprintf("%.4f", r.USDPer1k)
		}
		p := ""
		if r.Pareto {
			p = "★"
		}
		fmt.Printf("%-9s %-15s %-15s %-8.2f %-8.2f %-8.2f %-7.2f %-7d %-8d %-8s %-10s %s\n",
			r.Cell, truncate(r.Placement, 15), r.Leaves, r.CoveredAgree, r.ResidualAgree, r.Abstain, r.Invalid, r.P50MS, r.P95MS, usd, p, r.Note)
	}

	// Lane list: the rule first wherever it fires (it abstains on the residual,
	// so the next lane catches those), then allowed, up model cells clearing the
	// bar, ordered by leaves (closer to home first), then $, then p50.
	var lanes []FrontierRow
	for _, r := range rows {
		if r.Allowed && r.Up && r.Cell != "rule" && !strings.HasPrefix(r.Cell, "rule>") && r.Quality >= c.Bar {
			lanes = append(lanes, r)
		}
	}
	sort.SliceStable(lanes, func(i, j int) bool {
		a, b := lanes[i], lanes[j]
		if leavesRank[a.Leaves] != leavesRank[b.Leaves] {
			return leavesRank[a.Leaves] < leavesRank[b.Leaves]
		}
		ua, ub := a.USDPer1k, b.USDPer1k
		if ua >= 0 && ub >= 0 && ua != ub {
			return ua < ub
		}
		return a.P50MS < b.P50MS
	})
	fmt.Printf("\nlane list (bar: covered agreement ≥ %.2f; order: rule where it fires, then leaves ↑, $ ↑, p50 ↑):\n  rule", c.Bar)
	for _, l := range lanes {
		fmt.Printf(" → %s", l.Cell)
	}
	fmt.Println()
	fmt.Println("\nReading: cov=rule is agreement with the deterministic rule on commands it labels (the rule scores 1.00 there by construction).")
	fmt.Println("res=ref is agreement with the reference cell where no ground truth exists — it is agreement, not accuracy.")
}

func (c *FrontierCmd) printLabelled(rows []FrontierRow, nCmds, nCov, nRes int) {
	defs := "category names only"
	if c.Define {
		defs = "names + written definitions"
	}
	fmt.Printf("labels %s: %d commands (rule fires on %d, abstains on %d); prompt: %s; data class %s\n\n",
		c.Labels, nCmds, nCov, nRes, defs, c.DataClass)
	fmt.Printf("%-15s %-13s %-6s %-11s %-11s %-8s %-7s %-7s %-7s %-9s %-6s %s\n",
		"cell", "leaves", "acc", "acc|fires", "acc|abst", "abstain", "invalid", "p50ms", "p95ms", "$/1k", "pareto", "note")
	for _, r := range rows {
		if !r.Allowed || !r.Up {
			fmt.Printf("%-15s %-13s %s\n", r.Cell, r.Leaves, r.Note)
			continue
		}
		usd := "unpriced"
		if r.USDPer1k >= 0 {
			usd = fmt.Sprintf("%.4f", r.USDPer1k)
		}
		p := ""
		if r.Pareto {
			p = "★"
		}
		fmt.Printf("%-15s %-13s %-6.2f %-11.2f %-11.2f %-8.2f %-7.2f %-7d %-7d %-9s %-6s %s\n",
			r.Cell, r.Leaves, r.LabelAcc, r.LabelAccFires, r.LabelAccAbst, r.Abstain, r.Invalid, r.P50MS, r.P95MS, usd, p, r.Note)
	}
	fmt.Println("\nReading: acc counts an abstain as wrong. acc|fires and acc|abst split the set by whether the rule labels the command.")
	fmt.Println("rule>X answers with the rule where it fires and with X elsewhere: the lane list as one cell.")
}

// dump writes one JSONL line per sampled command so disagreements can be read,
// not just counted.
func (c *FrontierCmd) dump(answers map[string]map[string]cellAnswer, covered, residual []string, gold map[string]string) error {
	f, err := os.OpenFile(c.Dump, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	write := func(pool string, cmds []string) error {
		for _, cmd := range cmds {
			labels := map[string]string{}
			for cell, got := range answers {
				if a, ok := got[cmd]; ok {
					labels[cell] = a.label
				}
			}
			rec := map[string]any{"pool": pool, "cmd": cmd, "rule": detClassify(cmd), "labels": labels}
			if gold != nil {
				rec["gold"] = gold[cmd]
			}
			if err := enc.Encode(rec); err != nil {
				return err
			}
		}
		return nil
	}
	if err := write("covered", covered); err != nil {
		return err
	}
	return write("residual", residual)
}
