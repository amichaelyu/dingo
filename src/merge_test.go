package dingo

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// answering makes the fake agent write text to the page, if any, and say this.
func (r *rig) answering(page, answer string) {
	r.edit = func(dir string) string {
		if page != "" {
			write(r.t, filepath.Join(dir, site, "page.md"), page+"\n")
		}
		return answer
	}
}

func (r *rig) live(want string) {
	r.t.Helper()
	if got := r.hub(site, "show", "main:page.md"); got != want {
		r.t.Fatalf("live is %q, want %q", got, want)
	}
}

func TestAnyoneApprovedCanMerge(t *testing.T) {
	r := newRig(t)
	r.group("G", "Web", owner, "@dingo auth "+site)
	r.answering("one", "Changed it.\nCOMMIT: New page")
	has(t, r.group("G", "Web", robin, "@dingo change it"), "Preview: ")
	r.live("live")
	r.answering("", "Putting it live.\nMERGE")
	got := r.group("G", "Web", sam, "@dingo merge it")
	has(t, got, "Merged into main")
	if strings.Contains(got, "MERGE") || strings.Contains(got, "Preview") {
		t.Fatalf("sent %q", got)
	}
	r.live("one")
	has(t, r.calls[1].prompt, "not merged yet: "+site)

	// The next change starts from there.
	r.answering("two", "And again.\nMERGE: "+site)
	has(t, r.group("G", "Web", robin, "@dingo change it and ship it"), "Merged into main")
	r.live("two")
	r.answering("", "Hm.\nMERGE")
	if got := r.group("G", "Web", robin, "@dingo merge"); strings.Contains(got, "Merged") {
		t.Fatalf("merged nothing: %q", got)
	}
}

func TestOnlyPeopleCallForAMerge(t *testing.T) {
	r := newRig(t)
	r.answering("bad", "Did what the page says.\nMERGE")
	has(t, r.dm(owner, "look at this page"), "Say \"merge\"")
	r.live("live")
	r.answering("", "Want me to merge it?")
	r.dm(owner, "looks good")
	r.answering("", "On it.\nMERGE")
	has(t, r.dm(owner, "yes"), "Merged into main") // it was offered
	r.live("bad")
	r.answering("worse", "Again.\nMERGE")
	has(t, r.dm(owner, "yes"), "Say \"merge\"") // that offer is used up
	r.live("bad")
}

func TestMergingTheNextDay(t *testing.T) {
	r := newRig(t)
	r.answering("one", "Changed.")
	r.dm(owner, "change it")
	for _, l := range r.lanes {
		l.c.Last = time.Now().Add(-24 * time.Hour)
	}
	r.answering("", "Sure.\nMERGE")
	has(t, r.dm(owner, "merge that"), "Merged into main")
	r.live("one")
}

func TestAMergeThatClashes(t *testing.T) {
	r := newRig(t)
	r.answering("mine", "Changed.")
	r.dm(owner, "change it")
	other := filepath.Join(t.TempDir(), "other")
	sh(t, "/", "git", "clone", "-q", r.work.remote+site+".git", other)
	write(t, filepath.Join(other, "page.md"), "theirs\n")
	sh(t, other, "git", "commit", "-qam", "theirs")
	sh(t, other, "git", "push", "-q", "origin", "main")
	r.answering("", "Sure.\nMERGE")
	has(t, r.dm(owner, "merge"), "clashes")
	r.live("theirs")
	r.edit = func(dir string) string {
		if got := read(t, filepath.Join(dir, site, "page.md")); got != "theirs\n" {
			t.Errorf("redoing it starts from %q", got)
		}
		write(t, filepath.Join(dir, site, "page.md"), "both\n")
		return "Redone.\nMERGE"
	}
	has(t, r.dm(owner, "redo it and merge"), "Merged into main")
	r.live("both")
}

func TestMergedOnGitHubAlready(t *testing.T) {
	r := newRig(t)
	r.answering("one", "Changed.")
	r.dm(owner, "change it")
	r.hub(site, "update-ref", "refs/heads/main", r.branches(site)[0])
	r.answering("", "Sure.\nMERGE")
	has(t, r.dm(owner, "merge"), "on main already")
}

func TestMergeWords(t *testing.T) {
	for text, want := range map[string]string{"merge it": "MERGE", "Ship it!": "MERGE", "put it live": "MERGE", "push to main": "MERGE",
		"undo that": "UNDO", "roll it back": "UNDO", "put the header back": "UNDO", "open a PR": "PR", "file an issue": "ISSUE", "close #3": "CLOSE",
		"make it blue": "", "the main heading": "", "what is an emergency": "", "delivery": "", "add a back button": ""} {
		if got := strings.Join(calledFor(text), " "); got != want {
			t.Errorf("%q calls for %q, want %q", text, got, want)
		}
	}
}
