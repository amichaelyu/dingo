package dingo

import "testing"

func TestTheOwnersNameIsASetting(t *testing.T) {
	r := newRig(t)
	if got := r.named("Ask {owner}. Code: {source}"); got != "Ask Alex. Code: (source isn't set in config.yaml)" {
		t.Errorf("without settings: %q", got)
	}
	r.cfg.OwnerName, r.cfg.Source = "Sam", "git@example.com:sam/dingo.git"
	if got := r.named("Ask {owner}. Code: {source}"); got != "Ask Sam. Code: git@example.com:sam/dingo.git" {
		t.Errorf("with settings: %q", got)
	}
	r.answering("", "Sure.")
	r.group("G", "Web", owner, "@dingo auth "+site)
	has(t, r.group("G", "Web", robin, "@dingo default codex"), "only Sam")
}
