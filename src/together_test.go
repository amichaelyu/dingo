package dingo

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"dingo/src/agents"
	"dingo/src/connect"
)

// gated is a talker whose agent waits until it is let through, with quick
// messages combined.
func gated(t *testing.T) (r *rig, started, open chan bool) {
	r = talker(t)
	r.together = sameGo
	started, open = make(chan bool, 9), make(chan bool, 9)
	normal := r.work.Ask
	r.work.Ask = func(ctx context.Context, dir, prompt, resume string, o agents.Options) (string, string, error) {
		started <- true
		<-open
		if strings.Contains(prompt, "break") {
			return "", "", errors.New("broken")
		}
		return normal(ctx, dir, prompt, resume, o)
	}
	return r, started, open
}

func later(m connect.Message, by time.Duration) connect.Message {
	m.Sent += by.Milliseconds()
	return m
}

func TestTextsInARowAreOneRequest(t *testing.T) {
	r, started, open := gated(t)
	a, b, c := r.msg(owner, "what's the password"), r.msg(owner, "for the preview"), r.msg(owner, "of the site")
	c.Files = []connect.File{{Name: "x.png"}}
	r.handleMsg(a)
	<-started
	r.handleMsg(b)
	r.handleMsg(c)
	open <- true
	open <- true
	r.wg.Wait()
	if len(r.calls) != 2 || r.calls[1].resume != "S1" || len(r.sent()) != 1 || r.jobs() != 0 {
		t.Fatalf("%d requests, sent %q, %d left", len(r.calls), r.sent(), r.jobs())
	}
	has(t, r.calls[0].prompt, "Message 1 from Alex:\n\nwhat's the password")
	for _, s := range []string{"Message 2 from Alex:\n\nfor the preview", "Message 3", "1.png"} {
		has(t, r.calls[1].prompt, s)
	}
	if got := r.marksOn(a); !slices.Equal(got, []string{markSeen, markDone}) {
		t.Fatalf("the first got %v", got)
	}
	for _, m := range []connect.Message{b, c} {
		if got := r.marksOn(m); len(got) != 0 {
			t.Fatalf("%q got %v", m.Text, got)
		}
	}
}

func TestAnAdditionWhileWorkingHoldsTheAnswer(t *testing.T) {
	r, started, open := gated(t)
	r.handleMsg(r.msg(owner, "what's the password"))
	<-started
	r.handleMsg(later(r.msg(owner, "for the sv site"), 4*time.Second))
	open <- true
	<-started
	if len(r.sent()) != 0 {
		t.Fatalf("didn't hold the first answer: %q", r.sent())
	}
	open <- true
	r.wg.Wait()
	if len(r.calls) != 2 || r.calls[1].resume != "S1" || len(r.sent()) != 1 || r.jobs() != 0 {
		t.Fatalf("%d requests, sent %q", len(r.calls), r.sent())
	}
	has(t, r.calls[1].prompt, "one answer to everything")
}

func TestWhatStaysSeparate(t *testing.T) {
	for what, second := range map[string]func(*rig) connect.Message{
		"a later text":  func(r *rig) connect.Message { return later(r.msg(owner, "and this"), sameGo) },
		"another agent": func(r *rig) connect.Message { return r.msg(owner, "codex and this") },
	} {
		r, started, open := gated(t)
		r.handleMsg(r.msg(owner, "do this"))
		<-started
		r.handleMsg(second(r))
		open <- true
		open <- true
		r.wg.Wait()
		if len(r.sent()) != 2 {
			t.Errorf("%s: sent %q", what, r.sent())
		}
	}

	r, started, open := gated(t) // a command in between
	r.handleMsg(r.msg(owner, "do this"))
	<-started
	r.handleMsg(r.msg(owner, "use codex"))
	r.handleMsg(r.msg(owner, "something else"))
	open <- true
	open <- true
	r.wg.Wait()
	if len(r.sent()) != 3 || r.calls[1].resume == r.calls[0].resume {
		t.Errorf("a command: sent %q", r.sent())
	}

	r, started, open = gated(t) // two people in a group
	first := r.groupMsg("G", "Web", robin, "@dingo header")
	r.handleMsg(first)
	<-started
	r.handleMsg(r.groupMsg("G", "Web", sam, "@dingo footer"))
	r.handleMsg(inThread(first, r.groupMsg("G", "Web", robin, "in blue")))
	open <- true
	open <- true
	open <- true
	r.wg.Wait()
	if len(r.sent()) != 2 || len(r.calls) != 3 || r.calls[1].resume != "S1" || !strings.Contains(r.calls[1].prompt, "in blue") {
		t.Errorf("a group: sent %q", r.sent())
	}
}

func TestAnAdditionThatFailsKeepsTheAnswer(t *testing.T) {
	r, started, open := gated(t)
	r.handleMsg(r.msg(owner, "do this"))
	<-started
	r.handleMsg(r.msg(owner, "break"))
	open <- true
	open <- true
	r.wg.Wait()
	got := strings.Join(r.sent(), "|")
	has(t, got, "Done.")
	has(t, got, "couldn't do that")
	if r.jobs() != 0 {
		t.Fatal("a message was left waiting")
	}
}

func TestHeldAnswersDoGoOut(t *testing.T) {
	r, started, open := gated(t)
	r.handleMsg(r.msg(owner, "one"))
	for range maxRounds {
		<-started
		r.handleMsg(r.msg(owner, "more"))
		open <- true
	}
	open <- true
	r.wg.Wait()
	if len(r.sent()) != 2 || len(r.calls) != maxRounds+1 || r.jobs() != 0 {
		t.Fatalf("%d requests, sent %q", len(r.calls), r.sent())
	}
}

func TestBothPreviewsOfAHeldAnswer(t *testing.T) {
	r := newRig(t)
	r.together = sameGo
	started, open := make(chan bool, 9), make(chan bool, 9)
	n := 0
	r.edit = func(dir string) string {
		started <- true
		<-open
		if n++; n == 1 {
			write(t, dir+"/"+site+"/page.md", "changed\n")
		}
		return "Done."
	}
	r.handleMsg(r.msg(owner, "change it"))
	<-started
	r.handleMsg(r.msg(owner, "thanks"))
	open <- true
	open <- true
	r.wg.Wait()
	if len(r.sent()) != 1 {
		t.Fatalf("sent %q", r.sent())
	}
	has(t, r.sent()[0], "🐾 Preview: https://") // from the first round
}
