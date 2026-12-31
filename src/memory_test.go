package dingo

import (
	"strings"
	"testing"
)

func TestKeyDetailsReachLaterSessions(t *testing.T) {
	r := newRig(t)
	last := func() string { return r.calls[len(r.calls)-1].prompt }
	r.group("G", "Web", owner, "@dingo auth "+site)
	r.answering("", "No worries.\nREMEMBER: They use British spelling.\nREMEMBER: Launch is on 3 May.")
	if got := r.group("G", "Web", robin, "@dingo use british spelling"); strings.Contains(got, "REMEMBER") {
		t.Errorf("sent %q", got)
	}
	r.answering("", "Yep.\nFORGET: 2\nREMEMBER: Launch is on 9 May.\nREMEMBER: they use british spelling.")
	r.group("G", "Web", robin, "@dingo new")
	r.group("G", "Web", robin, "@dingo launch moved to the 9th")
	has(t, last(), "1. They use British spelling.\n2. Launch is on 3 May.")
	r.answering("", "Yep.")
	r.group("G", "Web", robin, "@dingo ok")
	has(t, last(), "2. Launch is on 9 May.\n)")
	r.group("G", "Web", robin, "@dingo thanks")
	if strings.Contains(last(), "Key details") {
		t.Errorf("told it twice: %q", last())
	}
	r.dm(owner, "hello")
	if strings.Contains(last(), "British") {
		t.Error("another chat got the details")
	}
	has(t, r.group("G", "Web", robin, "@dingo forget 1"), "Forgotten: They use British")
	got := r.group("G", "Web", robin, "@dingo memory")
	has(t, got, "1. Launch is on 9 May.")
	if strings.Contains(got, "British") {
		t.Errorf("still has it: %q", got)
	}
	has(t, r.group("G", "Web", robin, "@dingo forget 7"), "don't have a number 7")
}
