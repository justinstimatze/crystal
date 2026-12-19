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
			cur = &Episode{Project: project, Session: e.SessionID, Label: label,
				Start: e.Timestamp, End: e.Timestamp, HumanTurns: 1}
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
