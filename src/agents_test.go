package dingo

import (
	"strings"
	"testing"

	"github.com/amichaelyu/dingo/src/agents"
)

func TestAgentCommand(t *testing.T) {
	for in, want := range map[string]string{
		"codex": "use codex", "ChatGPT": "use codex", "use agy": "use agy", "switch to claude": "use claude", "use default": "use ",
		"default codex": "default codex", "login agy": "login agy", "agent": "agent ", "default": "agent ",
		"codex fix it": " ", "use it": " ", "login": " ", "claude is down": " ", "": " ",
	} {
		verb, a := agentCommand(in)
		got := verb + " "
		if a != nil {
			got += a.Cmd
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestSignInText(t *testing.T) {
	claude := "Opening browser to sign in…\nIf the browser didn't open, visit: \x1b]8;;https://claude.ai/x?a=1\x07https://claude.ai/x?a=1\x1b]8;;\x07\n"
	if got := signInText(agents.All["claude"], claude); got != "" {
		t.Errorf("told before it asked for the code: %q", got)
	}
	if got := signInText(agents.All["claude"], claude+"Paste code here if prompted > "); !strings.HasSuffix(got, "\n\nhttps://claude.ai/x?a=1") {
		t.Errorf("got %q", got)
	}
	codex := "Open \x1b[94mhttps://auth.openai.com/codex/device\x1b[0m\ncode \x1b[90m(expires)\x1b[0m\n \x1b[94mVRHV-GPRLT\x1b[0m\n"
	got := signInText(agents.All["codex"], codex)
	has(t, got, "VRHV-GPRLT")
	if !strings.HasSuffix(got, "https://auth.openai.com/codex/device") {
		t.Errorf("got %q", got)
	}
}
