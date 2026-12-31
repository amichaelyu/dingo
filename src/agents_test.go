package dingo

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestAgentAnswers(t *testing.T) {
	for _, x := range []struct{ agent, out, text, id, said string }{
		{"claude", `{"result":"Hi","session_id":"c1"}`, "Hi", "c1", ""},
		{"claude", `{"result":"Not logged in","session_id":"c1","is_error":true}`, "", "c1", "Not logged in"},
		{"codex", "noise\n" + `{"type":"thread.started","thread_id":"t1"}` + "\n" + `{"type":"error","message":"Reconnecting"}` + "\n" +
			`{"type":"item.completed","item":{"type":"agent_message","text":"first"}}` + "\n" + `{"type":"item.completed","item":{"type":"agent_message","text":"Hi"}}` + "\n" + `{"type":"turn.completed"}`, "Hi", "t1", ""},
		{"codex", `{"type":"thread.started","thread_id":"t1"}` + "\n" + `{"type":"turn.failed","error":{"message":"limit"}}`, "", "t1", "limit"},
		{"agy", `{"conversation_id":"a1","status":"SUCCESS","response":"Hi"}`, "Hi", "a1", ""},
		{"agy", `{"conversation_id":"a1","status":"ERROR","error":"quota"}`, "", "a1", "ERROR quota"},
	} {
		text, id, err := agents[x.agent].answer([]byte(x.out))
		var said agentError
		errors.As(err, &said)
		if text != x.text || id != x.id || said.text != x.said || (err != nil) != (x.said != "") {
			t.Errorf("%s: got %q %q %v", x.agent, text, id, err)
		}
	}
	for name, a := range agents {
		if _, _, err := a.answer(nil); err == nil {
			t.Errorf("%s: no output counts as an answer", name)
		}
	}
}

func TestAgentsNeverAskForPermission(t *testing.T) {
	o := options{rules: "RULES \"quoted\"", tmp: "/private/tmp/dingo/x"}
	for name, flag := range map[string]string{"claude": "--dangerously-skip-permissions", "agy": "--dangerously-skip-permissions", "codex": `default_permissions="dingo"`} {
		for _, resume := range []string{"", "id-1"} {
			args, stdin := agents[name].ask("do it", resume, o)
			all := strings.Join(args, " ") + stdin
			if !slices.Contains(args, flag) || !strings.Contains(all, "do it") || !strings.Contains(all, "RULES") || strings.Contains(all, "id-1") != (resume != "") {
				t.Errorf("%s: %q", name, args)
			}
		}
	}
	// In its own sandbox, Codex gets the limits that ours sets.
	args, _ := agents["codex"].ask("x", "", o)
	all := strings.Join(args, " ")
	for _, s := range []string{`"/private/tmp"="deny"`, `"/private/tmp/dingo/x"="write"`, "network={enabled=false}", "--ignore-user-config"} {
		has(t, all, s)
	}
	if strings.Contains(all, "bypass") {
		t.Error("Codex runs without a sandbox")
	}
}

func TestAgentCommand(t *testing.T) {
	for in, want := range map[string]string{
		"codex": "use codex", "ChatGPT": "use codex", "use agy": "use agy", "switch to claude": "use claude", "use default": "use ",
		"default codex": "default codex", "login agy": "login agy", "agent": "agent ", "default": "agent ",
		"codex fix it": " ", "use it": " ", "login": " ", "claude is down": " ", "": " ",
	} {
		verb, a := agentCommand(in)
		got := verb + " "
		if a != nil {
			got += a.cmd
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestSignInText(t *testing.T) {
	claude := "Opening browser to sign in…\nIf the browser didn't open, visit: \x1b]8;;https://claude.ai/x?a=1\x07https://claude.ai/x?a=1\x1b]8;;\x07\n"
	if got := signInText(agents["claude"], claude); got != "" {
		t.Errorf("told before it asked for the code: %q", got)
	}
	if got := signInText(agents["claude"], claude+"Paste code here if prompted > "); !strings.HasSuffix(got, "\n\nhttps://claude.ai/x?a=1") {
		t.Errorf("got %q", got)
	}
	codex := "Open \x1b[94mhttps://auth.openai.com/codex/device\x1b[0m\ncode \x1b[90m(expires)\x1b[0m\n \x1b[94mVRHV-GPRLT\x1b[0m\n"
	got := signInText(agents["codex"], codex)
	has(t, got, "VRHV-GPRLT")
	if !strings.HasSuffix(got, "https://auth.openai.com/codex/device") {
		t.Errorf("got %q", got)
	}
}
