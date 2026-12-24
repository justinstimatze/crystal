// Package episode splits Claude Code transcripts into human-started
// episodes and measures each one on several axes.
//
// An episode is one substantive prompt plus everything until the next
// substantive prompt. Short replies ("yes", "continue") stay inside the
// current episode and count as human turns, the attention axis. Prompts a
// plugin or hook injected start an episode labelled with that plugin's tag,
// so declared recurrence (a slash command, a plugin prompt) is grouped
// without reading what the user wrote.
//
// The package never returns prompt text. Callers get labels, behaviour
// tokens and numbers, which keeps the output safe to aggregate anywhere.
package episode

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Episode is one human-started unit of work and its measured axes.
type Episode struct {
	// ID is the transcript's own id for the prompt that started the episode.
	// A copied or forked session keeps it, so two episodes with one ID are
	// the same episode read twice. Empty when the transcript has none.
	ID      string `json:"id,omitempty"`
	Project string `json:"project"`
	Session string `json:"session"`
	// SessionStart is the first timestamp in the transcript, so a change
	// that only reaches sessions started after it can be split on.
	SessionStart time.Time `json:"session_start"`
	Label        string    `json:"label"` // "/slash", "plugin:tag" or "free"
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	Tokens       int64     `json:"tokens"`   // input + cache read + cache creation, summed over calls
	Out          int64     `json:"out"`      // output tokens
	PeakCtx      int64     `json:"peak_ctx"` // largest single-call input, the context the work ran at
	Calls        int       `json:"calls"`
	Tools        int       `json:"tools"`
	HumanTurns   int       `json:"human_turns"`
	// IdleAfter is the gap from this episode's last assistant event to the
	// next human prompt in the same session, or -1 when none followed. A
	// long gap after a hook-started episode means the session sat waiting.
	IdleAfter float64  `json:"idle_after_s"`
	Behaviour []string `json:"beh"`
	// Opening read: the episode's first tool call was a read. OpenKey hashes
	// its normalized input (digits and hex runs folded) so reads of the same
	// target recur under one key; OpenNamed says a path it read was written
	// in the prompt that started the episode; OpenTok is the input of the
	// call that issued it, the full-context turn an injected read would save.
	OpenKey   string `json:"open_key,omitempty"`
	OpenNamed bool   `json:"open_named,omitempty"`
	OpenTok   int64  `json:"open_tok,omitempty"`
}

// noteOpening records the episode's first tool call if it is a read.
func (e *Episode) noteOpening(b block, prompt string, m message) {
	if !IsRead(b.Name, b.Input) {
		return
	}
	e.OpenKey = openKey(b.Name, b.Input)
	e.OpenNamed = namesPath(prompt, b.Input)
	if m.Usage != nil {
		e.OpenTok = m.Usage.Input + m.Usage.CacheRead + m.Usage.CacheCreate
	}
}

// Prefetchable reports whether the opening read's target was known before
// the turn: named in the prompt, or a key at least minRepeat episodes of
// the same label share.
func (e Episode) Prefetchable(keyCount map[string]int, minRepeat int) bool {
	return e.OpenKey != "" && (e.OpenNamed || keyCount[e.OpenKey] >= minRepeat)
}

// Wall is the episode's wall-clock duration in seconds.
func (e Episode) Wall() float64 { return e.End.Sub(e.Start).Seconds() }

// shortWords is the length under which a plain reply stays in the
// current episode instead of starting a new one.
const shortWords = 6

var (
	autoRE   = regexp.MustCompile(`^\s*(<task-notification|<system-reminder|This session is being continued|Caveat:|<command-message>|<local-command|\[Request interrupted|<artifact-content|Stop hook feedback|<bash-|<user-memory)`)
	slashRE  = regexp.MustCompile(`<command-name>/?([\w:-]+)</command-name>`)
	leadRE   = regexp.MustCompile(`^\s*/([\w:-]+)`)
	pluginRE = regexp.MustCompile(`^\s*The ([\w.-]+) plugin sent a message:\s*\n?\s*(?:\[([\w:.-]+)\])?`)
)

// Label names the declared recurrence a prompt belongs to, and reports
// whether the prompt is automated noise that never starts an episode.
func Label(txt string) (label string, auto bool) {
	if m := slashRE.FindStringSubmatch(txt); m != nil {
		return "/" + m[1], false
	}
	if m := leadRE.FindStringSubmatch(txt); m != nil {
		return "/" + m[1], false
	}
	if m := pluginRE.FindStringSubmatch(txt); m != nil {
		tag := m[2]
		if tag == "" {
			tag = m[1]
		}
		return "plugin:" + tag, false
	}
	if autoRE.MatchString(txt) {
		return "", true
	}
	return "free", false
}

type entry struct {
	Type        string          `json:"type"`
	UUID        string          `json:"uuid"`
	IsSidechain bool            `json:"isSidechain"`
	IsMeta      bool            `json:"isMeta"`
	SessionID   string          `json:"sessionId"`
	Timestamp   time.Time       `json:"timestamp"`
	RequestID   string          `json:"requestId"`
	Message     json.RawMessage `json:"message"`
}

type message struct {
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
	Usage   *struct {
		Input       int64 `json:"input_tokens"`
		CacheRead   int64 `json:"cache_read_input_tokens"`
		CacheCreate int64 `json:"cache_creation_input_tokens"`
		Output      int64 `json:"output_tokens"`
	} `json:"usage"`
}

type block struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// userText returns the prompt text of a user entry, or ok=false when the
// entry carries tool results rather than something a person or plugin said.
func userText(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var bs []block
	if json.Unmarshal(raw, &bs) != nil {
		return "", false
	}
	var parts []string
	for _, b := range bs {
		if b.Type == "tool_result" {
			return "", false
		}
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n"), true
}

// ReadFile splits one transcript into episodes.
func ReadFile(path string) ([]Episode, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	project := filepath.Base(filepath.Dir(path))
	var (
		eps  []Episode
		cur  *Episode
		seen = map[string]bool{}
	)
	flush := func(next time.Time) {
		if cur == nil {
			return
		}
		cur.IdleAfter = -1
		if !next.IsZero() {
			cur.IdleAfter = next.Sub(cur.End).Seconds()
		}
		eps = append(eps, *cur)
		cur = nil
	}
	var first time.Time
	var prompt string // text that started cur, kept only to test OpenNamed
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var e entry
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.IsSidechain {
			continue
		}
		if first.IsZero() && !e.Timestamp.IsZero() {
			first = e.Timestamp
		}
		var m message
		if json.Unmarshal(e.Message, &m) != nil {
			continue
		}
		switch e.Type {
		case "user":
			if e.IsMeta {
				continue
			}
			txt, ok := userText(m.Content)
			if !ok {
				continue
			}
			label, auto := Label(txt)
			if auto {
				continue
			}
			if cur != nil && label == "free" && len(strings.Fields(txt)) < shortWords {
				cur.HumanTurns++
				continue
			}
			flush(e.Timestamp)
			cur = &Episode{ID: e.UUID, Project: project, Session: e.SessionID, Label: label,
				Start: e.Timestamp, End: e.Timestamp, HumanTurns: 1}
			prompt = txt
		case "assistant":
			if cur == nil {
				continue
			}
			if !e.Timestamp.IsZero() {
				cur.End = e.Timestamp
			}
			var bs []block
			_ = json.Unmarshal(m.Content, &bs)
			for _, b := range bs {
				if b.Type == "tool_use" {
					if cur.Tools == 0 {
						cur.noteOpening(b, prompt, m)
					}
					cur.Tools++
					cur.Behaviour = append(cur.Behaviour, Behave(b.Name, b.Input)...)
				}
			}
			id := m.ID
			if id == "" {
				id = e.RequestID
			}
			if seen[id] || m.Usage == nil {
				continue
			}
			seen[id] = true
			in := m.Usage.Input + m.Usage.CacheRead + m.Usage.CacheCreate
			cur.Tokens += in
			cur.Out += m.Usage.Output
			cur.Calls++
			if in > cur.PeakCtx {
				cur.PeakCtx = in
			}
		}
	}
	flush(time.Time{})
	for i := range eps {
		eps[i].SessionStart = first
	}
	return eps, sc.Err()
}

var segRE = regexp.MustCompile(`&&|\|\||;|\|`)

// readVerbs are Behave tokens for Bash segments that only look.
var readVerbs = map[string]bool{"cat": true, "tail": true, "head": true, "grep": true, "rg": true,
	"ls": true, "jq": true, "sed": true, "awk": true, "wc": true, "find": true, "cut": true,
	"sort": true, "uniq": true, "echo": true, "date": true, "sleep": true, "true": true,
	"git-log": true, "git-status": true, "git-diff": true, "git-show": true, "git-fetch": true,
	"gh-pr": true, "gh-run": true, "gh-api": true, "gh-issue": true}

var mcpReadRE = regexp.MustCompile(`(?i)(peek|read|get|list|view|status|digest|search|who)`)

// IsRead reports whether a tool call only gathers information: Read, a
// Bash pipeline made of look-only verbs, or an MCP tool named for reading.
func IsRead(name string, raw json.RawMessage) bool {
	switch {
	case name == "Read" || name == "Grep" || name == "Glob":
		return true
	case strings.HasPrefix(name, "mcp__"):
		p := strings.Split(name, "__")
		return mcpReadRE.MatchString(p[len(p)-1])
	case name != "Bash":
		return false
	}
	verbs := 0
	for _, t := range Behave(name, raw) {
		v, ok := strings.CutPrefix(t, "bash:")
		if !ok {
			continue
		}
		if i := strings.IndexByte(v, '-'); i > 0 && subcommandTools[v[:i]] {
			if !readVerbs[v] {
				return false
			}
			continue
		}
		if subcommandTools[v] {
			continue // its "tool-verb" token decides
		}
		if !readVerbs[v] {
			return false
		}
		verbs++
	}
	return verbs > 0
}

var foldRE = regexp.MustCompile(`[0-9a-f]{6,}|[0-9]+`)

// openKey hashes a read's tool name and input with digit and hex runs
// folded, so the same target on another day or session gets the same key.
func openKey(name string, raw json.RawMessage) string {
	h := sha256.Sum256([]byte(name + "\x00" + foldRE.ReplaceAllString(string(raw), "#")))
	return hex.EncodeToString(h[:6])
}

var pathRE = regexp.MustCompile(`[~\w.-]*/[\w./~-]+`)

// namesPath reports whether a path in the read's input also appears in the
// prompt, meaning the target was known before the model ran.
func namesPath(prompt string, raw json.RawMessage) bool {
	if prompt == "" {
		return false
	}
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	for _, v := range in {
		s, _ := v.(string)
		for _, p := range pathRE.FindAllString(s, -1) {
			if len(p) >= 8 && strings.Contains(prompt, p) {
				return true
			}
		}
	}
	return false
}

// subcommandTools are the CLIs whose first argument says what was done.
var subcommandTools = map[string]bool{"git": true, "gh": true, "go": true, "npm": true, "pnpm": true,
	"uv": true, "make": true, "docker": true, "modal": true, "cargo": true}

// Behave turns one tool call into tokens describing what it did: the tool,
// the skill or MCP server, the CLI verb, the kind of file touched. Never
// arguments, paths or content.
func Behave(name string, raw json.RawMessage) []string {
	if strings.HasPrefix(name, "mcp__") {
		p := strings.Split(name, "__")
		out := []string{"mcp:" + p[1]}
		if len(p) > 2 {
			out = append(out, "mcptool:"+p[1]+"__"+p[2])
		}
		return out
	}
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	str := func(k string) string { s, _ := in[k].(string); return s }
	out := []string{"tool:" + name}
	switch name {
	case "Skill":
		out = append(out, "skill:"+str("skill"))
	case "Agent":
		t := str("subagent_type")
		if t == "" {
			t = "default"
		}
		out = append(out, "agent:"+t)
	case "Bash":
		segs := segRE.Split(str("command"), -1)
		if len(segs) > 4 {
			segs = segs[:4]
		}
		for _, seg := range segs {
			w := strings.Fields(seg)
			for len(w) > 0 && (strings.Contains(w[0], "=") || w[0] == "sudo" || w[0] == "env" || w[0] == "time" || w[0] == "cd" || w[0] == "timeout") {
				if (w[0] == "cd" || w[0] == "timeout") && len(w) > 1 {
					w = w[2:]
				} else {
					w = w[1:]
				}
			}
			if len(w) == 0 {
				continue
			}
			base := filepath.Base(w[0])
			out = append(out, "bash:"+base)
			if subcommandTools[base] && len(w) > 1 && !strings.HasPrefix(w[1], "-") {
				out = append(out, "bash:"+base+"-"+w[1])
			}
		}
	case "Edit", "Write", "Read", "NotebookEdit":
		fp := str("file_path")
		kind := "w"
		if name == "Read" {
			kind = "r"
		}
		ext := filepath.Ext(fp)
		if ext == "" {
			ext = "noext"
		}
		out = append(out, kind+"ext:"+ext)
		switch filepath.Base(fp) {
		case "CLAUDE.md", "HANDOFF.md", "README.md", "MEMORY.md":
			out = append(out, kind+":"+filepath.Base(fp))
		}
		if strings.Contains(fp, "/memory/") {
			out = append(out, kind+":memory")
		}
	}
	return out
}

// Signatures labels each episode by what it distinctively did: the k
// behaviour tokens with the highest count × inverse document frequency,
// skipping tokens present in more than maxDF of all episodes (bash:echo,
// tool:Bash), sorted so the same mix always yields the same label. An
// episode with no tool use gets "beh:none". Deterministic, no model.
func Signatures(eps []Episode, k int, maxDF float64) []string {
	df := map[string]int{}
	for _, e := range eps {
		seen := map[string]bool{}
		for _, b := range e.Behaviour {
			if !seen[b] {
				seen[b] = true
				df[b]++
			}
		}
	}
	n := float64(len(eps))
	out := make([]string, len(eps))
	for i, e := range eps {
		tf := map[string]int{}
		for _, b := range e.Behaviour {
			tf[b]++
		}
		type sc struct {
			t string
			s float64
		}
		var scored []sc
		for t, c := range tf {
			d := float64(df[t])
			if d/n > maxDF {
				continue
			}
			scored = append(scored, sc{t, float64(c) * math.Log(n/d)})
		}
		sort.Slice(scored, func(a, b int) bool {
			return scored[a].s > scored[b].s || (scored[a].s == scored[b].s && scored[a].t < scored[b].t)
		})
		var keep []string
		for j := 0; j < len(scored) && j < k; j++ {
			keep = append(keep, scored[j].t)
		}
		sort.Strings(keep)
		if len(keep) == 0 {
			out[i] = "beh:none"
			continue
		}
		out[i] = "beh:" + strings.Join(keep, "+")
	}
	return out
}
