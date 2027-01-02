package dingo

import (
	"strings"
	"testing"
)

func TestAsksForNamesUntilGiven(t *testing.T) {
	r := newRig(t)
	r.group("G", "Web", owner, "@dingo auth "+site)
	r.answering("", "Sure.")
	for range 2 {
		has(t, r.group("G", "Web", robin, "@dingo hello"), askForName)
	}
	if got := r.dm(owner, "hello"); strings.Contains(got, askForName) {
		t.Errorf("asked the owner: %q", got)
	}
	r.group("G", "Web", robin, "@dingo hello")
	r.answering("", "G'day.\nNAME: Alex")
	has(t, r.group("G", "Web", robin, "alex"), "already know a Alex") // no tag: it answers the question
	r.answering("", "G'day.\nNAME: Bob")
	r.group("G", "Web", robin, "@dingo what's in the file")
	if got := r.people.Called(robin); got != "" {
		t.Errorf("took %q, which they never wrote", got)
	}
	r.answering("", "G'day Robin.\nNAME: Robin")
	if got := r.group("G", "Web", robin, "@dingo I'm robin"); strings.Contains(got, "NAME") || strings.Contains(got, askForName) || r.people.Called(robin) != "Robin" {
		t.Errorf("sent %q, called %q", got, r.people.Called(robin))
	}
	r.answering("one", "Changed.\nCOMMIT: New page")
	r.group("G", "Web", robin, "@dingo change it")
	has(t, r.hub(site, "log", "-1", "--format=%B", "new-page"), "Requested-by: Robin")
	has(t, r.command(parseCommand("name "+robin+" Robin K")), "call them Robin K")
	if _, approved := r.people.Name(robin); approved || r.people.Called(robin) != "Robin K" {
		t.Errorf("called %q, approved %t", r.people.Called(robin), approved)
	}
}
