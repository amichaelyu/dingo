package dingo

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSignature(t *testing.T) {
	claude, codex := agents["claude"], agents["codex"]
	for _, x := range []struct {
		a           *agent
		model, want string
	}{
		{claude, "claude-opus-5-6", "Claude Opus 5.6"},
		{claude, "claude-haiku-5-5-20261001", "Claude Haiku 5.5"},
		{claude, "claude-sonnet-5", "Claude Sonnet 5"},
		{claude, "claude-opus-5-6[1m]", "Claude Opus 5.6"},
		{claude, "something-else", "Claude (something-else)"},
		{codex, "gpt-6.2-sol", "Codex (gpt-6.2-sol)"},
		{agents["agy"], "", "Antigravity"},
	} {
		if got := signature(x.a, x.model, ""); got != x.want {
			t.Errorf("%q: got %q, want %q", x.model, got, x.want)
		}
	}
}

func TestFindingTheModel(t *testing.T) {
	out := `{"result":"Hi","modelUsage":{"claude-haiku-5-5":{"outputTokens":4},"claude-opus-5-6":{"outputTokens":90}}}`
	if got := agents["claude"].model([]byte(out), options{}, ""); got != "claude-opus-5-6" {
		t.Errorf("Claude: %q", got)
	}
	home := t.TempDir()
	write(t, filepath.Join(home, "sessions/2026/12/30/rollout-x-abc.jsonl"), `{"type":"turn_context","payload":{"model":"old"}}
{"type":"other","payload":{"model":"side"}}
{"type":"turn_context","payload":{"model":"gpt-6.2-sol"}}
`)
	if got := agents["codex"].model(nil, options{home: home}, "abc"); got != "gpt-6.2-sol" {
		t.Errorf("Codex: %q", got)
	}
	if got := agents["codex"].model(nil, options{home: home}, "missing"); got != "" {
		t.Errorf("Codex without a file: %q", got)
	}
}

func TestTheModelIsInTheSignature(t *testing.T) {
	r := talker(t)
	normal := r.work.ask
	r.work.ask = func(ctx context.Context, dir, prompt, resume string, o options) (string, string, error) {
		*o.used = "claude-opus-5-6"
		return normal(ctx, dir, prompt, resume, o)
	}
	has(t, r.dm(owner, "hi"), "\n\n— Claude Opus 5.6")
}
