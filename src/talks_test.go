package dingo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"dingo/src/agents"
	"dingo/src/connect"
	"dingo/src/texts"
	"dingo/src/util"
	"dingo/src/work"
)

// talker makes the fake agent keep separate conversations, S1, S2 and so on.
func talker(t *testing.T) *rig {
	t.Helper()
	r := newBareRig(t, t.TempDir(), nil)
	r.people.Allow(robin, "Robin")
	r.people.Allow(sam, "Sam")
	n := 0
	r.work.Ask = func(_ context.Context, dir, prompt, resume string, o agents.Options) (string, string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if resume == "" {
			n++
			resume = fmt.Sprint("S", n)
		}
		r.calls = append(r.calls, call{dir, prompt, resume, o})
		if r.edit != nil {
			return r.edit(dir), resume, nil
		}
		return "Done.", resume, nil
	}
	return r
}

// in delivers a message and returns the conversation it went to, or "".
func (r *rig) in(m connect.Message) string {
	n := len(r.calls)
	r.deliver(m)
	if len(r.calls) == n {
		return ""
	}
	return r.calls[n].resume
}

// under makes a message a reply to a text with this id.
func under(id string, m connect.Message) connect.Message {
	m.Thread, m.InThread, m.Reply = id, true, json.RawMessage(`"`+id+`"`)
	return m
}

func (r *rig) want(what string, m connect.Message, talk string) {
	r.t.Helper()
	if got := r.in(m); got != talk {
		r.t.Fatalf("%s: went to %q, want %q", what, got, talk)
	}
}

func TestADirectChatIsOneConversation(t *testing.T) {
	r := talker(t)
	r.want("first", r.msg(owner, "hi"), "S1")
	first := fmt.Sprint("sent-", r.out.ids)
	if r.out.thread != "" {
		t.Fatal("a direct chat got a thread")
	}
	r.want("follow-up", r.msg(owner, "yes"), "S1")
	r.want("another agent", r.msg(owner, "codex look at this"), "S2")
	if a := r.calls[2].Agent.Cmd; a != "codex" {
		t.Fatalf("ran %s", a)
	}
	r.want("after naming one", r.msg(owner, "and this"), "S2")
	r.want("reply to an old answer", under(first, r.msg(owner, "about that")), "S1")
	if r.out.thread != `"`+first+`"` {
		t.Fatalf("answered under %q", r.out.thread)
	}
	r.want("after going back", r.msg(owner, "more"), "S1")
	r.edit = func(string) string { return "Fresh start.\nNEW SESSION" }
	if got := r.dm(owner, "new"); !strings.HasPrefix(got, "Fresh start.") || strings.Contains(got, "SESSION") {
		t.Fatalf("new: sent %q", got)
	}
	r.edit = nil
	r.want("after new", r.msg(owner, "hello"), "S3")
}

func TestGroupSessions(t *testing.T) {
	r := talker(t)
	g := func(from, text string) connect.Message { return r.groupMsg("G", "Web", from, text) }
	first := g(robin, "@dingo header")
	r.want("first", first, "S1")
	thread := string(first.Reply)
	if r.out.thread != thread {
		t.Fatal("the answer isn't in the message's thread")
	}
	r.want("someone else", g(sam, "@dingo footer"), "S1")
	again := g(robin, "@dingo bigger")
	r.want("tagged again", again, "S1")
	if r.out.thread != string(again.Reply) {
		t.Fatal("the answer isn't where they asked")
	}
	r.want("in the thread, by someone else", inThread(first, g(sam, "and red")), "S1")
	r.want("chatter", g(robin, "lol"), "")
	r.want("a thread Dingo isn't in", inThread(g(sam, "x"), g(robin, "y")), "")
	r.edit = func(string) string { return "Fresh start. What's next?\nNEW SESSION" }
	r.deliver(g(robin, "@dingo new"))
	r.edit = nil
	r.want("after new", g(robin, "@dingo hi"), "S2")
	for _, l := range r.lanes {
		for _, x := range l.c.Talks {
			x.Used = time.Now().Add(-sameTopic - time.Minute)
		}
	}
	r.want("much later", g(robin, "@dingo hi"), "S3")
	r.want("an old thread", inThread(first, g(robin, "still there?")), "S1")
}

func TestAnsweringAQuestionNeedsNoTag(t *testing.T) {
	r := talker(t)
	g := func(from, text string) connect.Message { return r.groupMsg("G", "Web", from, text) }
	ask := func() {
		r.edit = func(string) string { return "Which colour? 🐾" }
		r.deliver(g(robin, "@dingo change it"))
		r.edit = nil
	}
	ask()
	r.want("the answer", g(robin, "teal"), "S1")
	r.want("the message after", g(robin, "nice"), "")
	ask()
	r.want("someone else speaks first", g(sam, "haha"), "")
	r.want("then the answer", g(robin, "teal"), "")
	ask()
	q := r.asked["G"]
	q.at = time.Now().Add(-answerSoon - time.Second)
	r.asked["G"] = q
	r.want("too late", g(robin, "teal"), "")
	ask()
	r.want("in another chat", r.groupMsg("H", "Other", robin, "teal"), "")
	for text, want := range map[string]bool{"Which one?": true, "Red or blue? 🐾": true, "**Sure?**": true, "Why? Because.": false, "ok": false, "": false} {
		if texts.Asks(text) != want {
			t.Errorf("asks(%q) isn't %t", text, want)
		}
	}
}

func TestOnlyTheOwnerChangesAgents(t *testing.T) {
	r := talker(t)
	ran := func(m connect.Message) string {
		r.in(m)
		return r.calls[len(r.calls)-1].Agent.Cmd
	}
	g := func(from, text string) connect.Message { return r.groupMsg("G", "Web", from, text) }
	if a := ran(g(robin, "@dingo hi")); a != "claude" {
		t.Fatalf("the default is %s", a)
	}
	has(t, r.deliver(g(robin, "@dingo codex")), "only Alex")
	has(t, r.dm(robin, "default codex"), "only Alex")
	if a := ran(g(robin, "@dingo codex hi")); a != "codex" {
		t.Fatalf("picking one for a session ran %s", a)
	}
	has(t, r.deliver(g(owner, "@dingo codex")), "Codex")
	if a := ran(g(sam, "@dingo hi")); a != "codex" {
		t.Fatalf("the chat's agent is %s", a)
	}
	if a := ran(r.msg(sam, "hi")); a != "claude" {
		t.Fatalf("another chat changed to %s", a)
	}
	has(t, r.dm(owner, "default agy"), "Antigravity")
	if a := ran(r.msg(sam, "new agent please")); a != "agy" {
		t.Fatalf("after the default changed it ran %s", a)
	}
	r.deliver(g(owner, "@dingo use default"))
	if a := ran(g(sam, "@dingo hi")); a != "agy" {
		t.Fatalf("back on the default it ran %s", a)
	}
}

// marksOn lists the reactions a message got.
func (r *rig) marksOn(m connect.Message) (marks []string) {
	r.out.mu.Lock()
	defer r.out.mu.Unlock()
	for _, x := range r.out.marks {
		if mark, ok := strings.CutPrefix(x, string(m.Self)); ok {
			marks = append(marks, mark)
		}
	}
	return marks
}

func TestReactions(t *testing.T) {
	r := talker(t)
	check := func(what string, m connect.Message, want ...string) {
		t.Helper()
		if got := r.marksOn(m); !slices.Equal(got, want) {
			t.Fatalf("%s: reactions %v, want %v", what, got, want)
		}
	}
	for _, text := range []string{"hello", "ping", "agent", "new", "default claude"} {
		m := r.msg(owner, text)
		r.deliver(m)
		check(text, m, markSeen, markDone)
	}
	chatter, stranger := r.groupMsg("G", "Web", robin, "lol"), r.msg("+15550000009", "hi")
	r.deliver(chatter)
	r.deliver(stranger)
	check("chatter", chatter)
	check("a stranger", stranger)

	r.out.down = 2
	late := r.msg(owner, "ping")
	r.deliver(late)
	eventually(t, "the reply", func() bool { return r.jobs() == 0 })
	r.wg.Wait()
	check("a reply that took three tries", late, markSeen, markDone)

	r.work.Ask = func(context.Context, string, string, string, agents.Options) (string, string, error) {
		return "", "", errors.New("broken")
	}
	m := r.msg(owner, "do it")
	r.deliver(m)
	check("a failure", m, markSeen, markFailed)
	if len(r.out.told) > 0 {
		t.Fatalf("said %q as well", r.out.told)
	}
}

func TestAWaitingMessageIsMarkedAtOnce(t *testing.T) {
	r := talker(t)
	normal, stuck := r.work.Ask, make(chan bool)
	r.work.Ask = func(ctx context.Context, dir, prompt, resume string, o agents.Options) (string, string, error) {
		<-stuck
		return normal(ctx, dir, prompt, resume, o)
	}
	a, b := r.msg(owner, "one"), r.msg(owner, "two")
	r.handleMsg(a)
	r.handleMsg(b)
	eventually(t, "both marks", func() bool { return len(r.marksOn(a)) == 1 && len(r.marksOn(b)) == 1 })
	close(stuck)
	r.wg.Wait()
	if !slices.Equal(r.marksOn(b), []string{markSeen, markDone}) {
		t.Fatalf("reactions %v", r.marksOn(b))
	}
}

func TestAnswersAreSigned(t *testing.T) {
	r := talker(t)
	if got := r.dm(owner, "hi"); got != "Done.\n\n— Claude" {
		t.Fatalf("got %q", got)
	}
	r.edit = func(string) string { return "One\n---\nTwo" }
	if got := r.dm(owner, "codex hi"); got != "One\nTwo\n\n— Codex" {
		t.Fatalf("got %q", got)
	}
	if got := r.dm(owner, "ping"); strings.Contains(got, "—") {
		t.Fatalf("signed something no agent wrote: %q", got)
	}
}

func TestStrangersInGroupsAreToldOnce(t *testing.T) {
	r := newBareRig(t, t.TempDir(), nil)
	for range 3 {
		r.group("G", "Web", robin, "@dingo hi")
		r.group("G", "Web", robin, "chatter")
	}
	r.dm(robin, "hi")
	if len(r.out.told) != 1 || len(r.calls) != 0 || len(r.sent()) != 0 {
		t.Fatalf("told %q, sent %q, %d requests", r.out.told, r.sent(), len(r.calls))
	}
}

func TestStuckContactsHoldNothingUp(t *testing.T) {
	r := newBareRig(t, t.TempDir(), nil)
	r.wg.Wait() // for the owner's own contact
	stuck, tries := make(chan bool), 0
	r.people.Contact = func(string, string) (bool, error) {
		tries++
		<-stuck
		return false, errors.New("killed")
	}
	r.handleMsg(r.groupMsg("G", "Web", owner, "@dingo auth"))
	r.command(parseCommand("allow " + robin + " Robin"))
	eventually(t, "the reply", func() bool { return len(r.sent()) == 1 })
	r.handleMsg(r.msg(robin, "ping"))
	eventually(t, "an answer to someone else", func() bool { return len(r.sent()) == 2 })
	close(stuck)
	r.wg.Wait()
	if tries != 2 { // one per request: the rest are skipped after a failure
		t.Fatalf("%d tries", tries)
	}
}

func TestPartsOfAnAnswer(t *testing.T) {
	r := talker(t)
	first := r.msg(owner, "one")
	r.deliver(first)
	r.edit = func(string) string { return "Main.\n---\nREPLY 1\nAbout the first." }
	r.dm(owner, "two")
	if r.out.thread != string(first.Reply) {
		t.Fatalf("the second part went under %q", r.out.thread)
	}
	has(t, r.calls[1].prompt, "Message 2 from Alex")

	// A part that went out isn't sent again when a later one fails.
	before := len(r.sent())
	r.edit = func(string) string { return "A\n---\nB\n---\nC" }
	r.out.failAfter = 1
	r.dm(owner, "three")
	eventually(t, "all parts", func() bool { return r.jobs() == 0 })
	if got := strings.Join(r.sent()[before:], "|"); got != "A|B|C\n\n— Claude" {
		t.Fatalf("sent %q", got)
	}
}

func TestOldChatsAreUpgraded(t *testing.T) {
	r := talker(t)
	key := r.msg(owner, "").Chat.ID
	r.st.Chats[key] = &work.Chat{ID: util.Hash(key), Title: "Alex", Dir: "Alex", Claude: "old-one"}
	r.want("the first message", r.msg(owner, "hi"), "old-one")
}
