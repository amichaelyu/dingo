package agents

import (
	"path/filepath"
	"testing"
)

func TestSignature(t *testing.T) {
	claude, codex := All["claude"], All["codex"]
	for _, x := range []struct {
		a           *Agent
		model, want string
	}{
		{claude, "claude-opus-5-6", "Claude Opus 5.6"},
		{claude, "claude-haiku-5-5-20261001", "Claude Haiku 5.5"},
		{claude, "claude-sonnet-5", "Claude Sonnet 5"},
		{claude, "claude-opus-5-6[1m]", "Claude Opus 5.6"},
		{claude, "something-else", "Claude (something-else)"},
		{codex, "gpt-6.2-sol", "Codex (gpt-6.2-sol)"},
		{All["agy"], "", "Antigravity"},
		{All["agy"], "gemini-4-hydrogen", "Antigravity Gemini 4 Hydrogen"},
	} {
		if got := Signature(x.a, x.model, ""); got != x.want {
			t.Errorf("%q: got %q, want %q", x.model, got, x.want)
		}
	}
}

func TestFindingTheModel(t *testing.T) {
	out := `{"result":"Hi","modelUsage":{"claude-haiku-5-5":{"outputTokens":4},"claude-opus-5-6":{"outputTokens":90}}}`
	if got := All["claude"].model([]byte(out), Options{}, ""); got != "claude-opus-5-6" {
		t.Errorf("Claude: %q", got)
	}
	home := t.TempDir()
	write(t, filepath.Join(home, "sessions/2026/12/30/rollout-x-abc.jsonl"), `{"type":"turn_context","payload":{"model":"old"}}
{"type":"other","payload":{"model":"side"}}
{"type":"turn_context","payload":{"model":"gpt-6.2-sol"}}
`)
	if got := All["codex"].model(nil, Options{Home: home}, "abc"); got != "gpt-6.2-sol" {
		t.Errorf("Codex: %q", got)
	}
	if got := All["codex"].model(nil, Options{Home: home}, "missing"); got != "" {
		t.Errorf("Codex without a file: %q", got)
	}
}
