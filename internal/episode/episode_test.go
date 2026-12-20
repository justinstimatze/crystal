package episode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLabel(t *testing.T) {
	cases := map[string]struct {
		label string
		auto  bool
	}{
		"<command-name>/loop</command-name> do the thing":            {"/loop", false},
		"/compact keep the plan":                                     {"/compact", false},
		"The demo plugin sent a message:\n[demo-save] Save the plan": {"plugin:demo-save", false},
		"<system-reminder>noise</system-reminder>":                   {"", true},
		"please refactor the parser":                                 {"free", false},
	}
	for in, want := range cases {
		l, a := Label(in)
		if l != want.label || a != want.auto {
			t.Errorf("Label(%q) = %q,%v want %q,%v", in, l, a, want.label, want.auto)
		}
	}
}

// A synthetic transcript: a plugin-started episode, a short reply that stays
// inside it, then a real prompt ten minutes later that starts a new episode.
const synth = `{"type":"user","sessionId":"s","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"The demo plugin sent a message:\n[demo-save] Save the plan"}}
{"type":"assistant","sessionId":"s","timestamp":"2026-01-01T00:00:30Z","message":{"id":"m1","content":[{"type":"tool_use","name":"Write","input":{"file_path":"/x/HANDOFF.md"}}],"usage":{"input_tokens":10,"cache_read_input_tokens":1000,"cache_creation_input_tokens":0,"output_tokens":5}}}
{"type":"assistant","sessionId":"s","timestamp":"2026-01-01T00:00:31Z","message":{"id":"m1","content":[{"type":"text","text":"saved"}],"usage":{"input_tokens":10,"cache_read_input_tokens":1000,"cache_creation_input_tokens":0,"output_tokens":5}}}
{"type":"user","sessionId":"s","timestamp":"2026-01-01T00:00:40Z","message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}
{"type":"user","sessionId":"s","timestamp":"2026-01-01T00:01:00Z","message":{"role":"user","content":"ok"}}
{"type":"assistant","sessionId":"s","timestamp":"2026-01-01T00:01:01Z","message":{"id":"m2","content":[{"type":"tool_use","name":"Bash","input":{"command":"cd /x && git commit -m y"}}],"usage":{"input_tokens":5,"cache_read_input_tokens":2000,"cache_creation_input_tokens":0,"output_tokens":3}}}
{"type":"user","sessionId":"s","timestamp":"2026-01-01T00:11:01Z","message":{"role":"user","content":"now write the parser tests for the new format please"}}
{"type":"assistant","sessionId":"s","timestamp":"2026-01-01T00:11:05Z","message":{"id":"m3","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}
`

func TestReadFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "proj", "s.jsonl")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(synth), 0o600); err != nil {
		t.Fatal(err)
	}
	eps, err := ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("got %d episodes, want 2", len(eps))
	}
	e := eps[0]
	if e.Label != "plugin:demo-save" || e.HumanTurns != 2 || e.Calls != 2 || e.Tools != 2 {
		t.Errorf("first episode = %+v", e)
	}
	if e.Tokens != 1010+2005 || e.PeakCtx != 2005 {
		t.Errorf("tokens %d peak %d, want 3015 and 2005 (duplicate message id counted once)", e.Tokens, e.PeakCtx)
	}
	if e.IdleAfter != 600 {
		t.Errorf("idle after = %v, want 600", e.IdleAfter)
	}
	beh := strings.Join(e.Behaviour, " ")
	for _, want := range []string{"wext:.md", "w:HANDOFF.md", "bash:git-commit"} {
		if !strings.Contains(beh, want) {
			t.Errorf("behaviour %q missing %s", beh, want)
		}
	}
	if eps[1].SessionStart != e.Start || e.SessionStart != e.Start {
		t.Errorf("session start %v, want %v", eps[1].SessionStart, e.Start)
	}
	if eps[1].Label != "free" || eps[1].IdleAfter != -1 {
		t.Errorf("second episode = %+v", eps[1])
	}
}

func TestSignatures(t *testing.T) {
	eps := []Episode{
		{Behaviour: []string{"tool:Bash", "wext:.go", "wext:.go", "bash:go-test"}},
		{Behaviour: []string{"tool:Bash", "mcp:browser", "mcp:browser"}},
		{Behaviour: []string{"tool:Bash"}},
		{},
	}
	got := Signatures(eps, 1, 0.5)
	want := []string{"beh:wext:.go", "beh:mcp:browser", "beh:none", "beh:none"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("episode %d: got %q want %q", i, got[i], want[i])
		}
	}
}

func TestOpeningRead(t *testing.T) {
	const tr = `{"type":"user","sessionId":"s","timestamp":"2026-01-01T00:00:00Z","message":{"content":"The demo plugin sent a message:\n[demo] task done, output at /tmp/x/tasks/b1.output"}}
{"type":"assistant","sessionId":"s","timestamp":"2026-01-01T00:00:01Z","message":{"id":"m1","content":[{"type":"tool_use","name":"Bash","input":{"command":"cat /tmp/x/tasks/b1.output | tail -5"}}],"usage":{"input_tokens":1,"cache_read_input_tokens":900,"output_tokens":1}}}
{"type":"user","sessionId":"s","timestamp":"2026-01-01T00:01:00Z","message":{"content":"please fix the failing parser test now"}}
{"type":"assistant","sessionId":"s","timestamp":"2026-01-01T00:01:01Z","message":{"id":"m2","content":[{"type":"tool_use","name":"Bash","input":{"command":"cat a.txt > b.txt && git commit -am x"}}],"usage":{"input_tokens":1,"output_tokens":1}}}
`
	p := filepath.Join(t.TempDir(), "proj", "s.jsonl")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(tr), 0o600); err != nil {
		t.Fatal(err)
	}
	eps, err := ReadFile(p)
	if err != nil || len(eps) != 2 {
		t.Fatalf("eps %d err %v", len(eps), err)
	}
	if e := eps[0]; e.OpenKey == "" || !e.OpenNamed || e.OpenTok != 901 || !e.Prefetchable(nil, 3) {
		t.Errorf("named read not caught: %+v", e)
	}
	if eps[1].OpenKey != "" {
		t.Errorf("git commit counted as a read: %+v", eps[1])
	}
	// Same target on another day folds to the same key.
	a := openKey("Read", []byte(`{"file_path":"/h/2026-12-01-1797725986621.md"}`))
	b := openKey("Read", []byte(`{"file_path":"/h/2026-12-19-1797799999999.md"}`))
	if a != b {
		t.Errorf("dated paths gave different keys %s %s", a, b)
	}
}
