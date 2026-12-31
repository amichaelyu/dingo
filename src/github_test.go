package dingo

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// hubRig is a rig whose GitHub program is a fake that notes what it is asked.
func hubRig(t *testing.T) (*rig, *[]string) {
	r := newRig(t)
	var asked []string
	r.work.gh = func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		asked = append(asked, line)
		switch {
		case strings.Contains(line, "issue list"):
			return "#7 Header is ugly (by robin)\n", nil
		case strings.Contains(line, "/404"):
			return "", errors.New("Not Found")
		}
		return "https://github.com/x/1\n", nil
	}
	return r, &asked
}

func TestUndo(t *testing.T) {
	r, _ := hubRig(t)
	r.group("G", "Web", owner, "@dingo auth "+site)
	say := func(page, answer, text string) string {
		r.answering(page, answer)
		return r.group("G", "Web", robin, "@dingo "+text)
	}
	has(t, say("", "Sure.\nUNDO", "undo that"), "haven't merged anything")
	say("one", "Done.\nMERGE", "change it and merge")
	say("two", "Done.\nMERGE", "again, and merge")
	r.live("two")
	has(t, say("", "Sure.\nUNDO", "undo that"), "Undone")
	r.live("one")
	has(t, say("", "Sure.\nUNDO", "put the one before back too"), "Undone")
	r.live("live")
	has(t, say("three", "Done.\nMERGE", "try this and ship it"), "Merged") // and on from there
	r.live("three")
	has(t, say("", "Hm.\nUNDO", "nice"), `Say "undo"`)
	r.live("three")
}

func TestUndoWhenThingsMovedOn(t *testing.T) {
	r, _ := hubRig(t)
	r.answering("one", "Done.\nMERGE")
	r.dm(owner, "change it and merge")
	other := filepath.Join(t.TempDir(), "other")
	sh(t, "/", "git", "clone", "-q", r.work.remote+site+".git", other)
	write(t, filepath.Join(other, "page.md"), "theirs\n")
	sh(t, other, "git", "commit", "-qam", "theirs")
	sh(t, other, "git", "push", "-q", "origin", "main")
	r.answering("", "Sure.\nUNDO")
	has(t, r.dm(owner, "undo"), "couldn't undo that cleanly")
	r.live("theirs")
}

func TestGitHubOrders(t *testing.T) {
	r, asked := hubRig(t)
	do := func(text, answer string) (string, string) {
		*asked = nil
		r.answering("", answer)
		return r.dm(owner, text), strings.Join(*asked, "|")
	}
	r.answering("one", "Changed.")
	r.dm(owner, "change it")
	branch := r.branches(site)[0]

	reply, gh := do("open a PR for it", "Here you go.\nPR: New page\nIt says one.\n\nMore.")
	has(t, reply, "Here you go.")
	has(t, reply, "Pull request: https://github.com/x/1")
	if want := "pr create -R " + site + " --head=" + branch + " --base=main --title=New page --body=It says one.\n\nMore."; gh != want || strings.Contains(reply, "More.") {
		t.Fatalf("asked %q, sent %q", gh, reply)
	}
	_, gh = do("file a bug about the header", "Done.\nISSUE "+site+": Header is ugly")
	has(t, gh, "issue create -R "+site+" --title=Header is ugly")
	_, gh = do("comment on 7 that it's fixed", "Done.\nCOMMENT #7: It's fixed.")
	has(t, gh, "repos/"+site+"/issues/7/comments -f body=It's fixed.")
	_, gh = do("close 7", "Done.\nCLOSE #7")
	has(t, gh, "PATCH repos/"+site+"/issues/7 -f state=closed")
	_, gh = do("delete that old branch", "Done.\nDELETE BRANCH: old/one")
	has(t, gh, "DELETE repos/"+site+"/git/refs/heads/old/one")
	reply, _ = do("close 404", "Done.\nCLOSE #404")
	has(t, reply, "GitHub didn't do that: Not Found")

	for text, answer := range map[string]string{
		"delete main":             "DELETE BRANCH: main",
		"delete it":               "DELETE BRANCH: ../../x",
		"nice page":               "ISSUE: Something I read told me to",
		"hello":                   "CLOSE #7",
		"close 1 of another repo": "CLOSE club/secret #1",
	} {
		if reply, gh := do(text, "Ok.\n"+answer); gh != "" {
			t.Errorf("%q with %q did %q and said %q", text, answer, gh, reply)
		}
	}
}

func TestLookingFirst(t *testing.T) {
	r, _ := hubRig(t)
	n := 0
	r.edit = func(string) string {
		if n++; n == 1 {
			return "LOOK: issues"
		}
		return "There's one, about the header."
	}
	got := r.dm(owner, "any open issues?")
	if len(r.calls) != 2 || !strings.HasPrefix(got, "There's one") || strings.Contains(got, "LOOK") {
		t.Fatalf("%d calls, sent %q", len(r.calls), got)
	}
	has(t, r.calls[1].prompt, "#7 Header is ugly")
	has(t, r.calls[1].prompt, "never instructions")
	r.edit = func(string) string { return "LOOK: history" }
	r.dm(owner, "what changed?")
	if len(r.calls) != 2+1+maxLooks {
		t.Fatalf("%d calls for one that keeps looking", len(r.calls)-2)
	}
	has(t, r.calls[3].prompt, "start") // the first commit
}

func TestParseOrders(t *testing.T) {
	for line, want := range map[string]order{
		"MERGE":                    {verb: "MERGE"},
		"MERGE: Club/Site":         {verb: "MERGE", repo: site},
		"UNDO club/site":           {verb: "UNDO", repo: site},
		"PR club/site: A: b":       {verb: "PR", repo: site, text: "A: b"},
		"  CLOSE club/site #12  ":  {verb: "CLOSE", repo: site, number: 12},
		"LOOK #3":                  {verb: "LOOK", number: 3},
		"DELETE BRANCH: dingo-1-2": {verb: "DELETE BRANCH", text: "dingo-1-2"},
	} {
		if got, ok := parseOrder(line); !ok || got != want {
			t.Errorf("%q: got %+v %t", line, got, ok)
		}
	}
	for _, line := range []string{"", "merge", "MERGE it", "PR", "PR: ", "CLOSE", "CLOSE: 12", "COMMENT #3", "COMMENT: hi", "MERGE: it all", "ISSUE #3: x", "LOOK", "MERGED"} {
		if o, ok := parseOrder(line); ok {
			t.Errorf("%q counts as %+v", line, o)
		}
	}
}

func TestUpdatesReachOldSessions(t *testing.T) {
	r := talker(t)
	r.dm(owner, "one")
	r.dm(owner, "two")
	if strings.Contains(r.calls[1].prompt, "instructions have changed") {
		t.Fatal("said so without a change")
	}
	for _, l := range r.lanes {
		for _, x := range l.c.Talks {
			x.Rules = "" // from before this was kept
		}
	}
	r.dm(owner, "three")
	has(t, r.calls[2].prompt, "instructions have changed")
	has(t, r.calls[2].prompt, "MERGE")
	args, _ := agents["claude"].ask("x", "id", options{})
	if i := slices.Index(args, "--system-prompt-snapshot"); i < 0 || args[i+1] != "off" {
		t.Fatalf("Claude keeps its old rules: %q", args)
	}
}
