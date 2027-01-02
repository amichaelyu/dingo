package dingo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"dingo/src/agents"
	"dingo/src/connect"
)

// FuzzConversation plays random conversations. Each three bytes are a message:
// who and where, what, and which earlier message it replies to, if any.
func FuzzConversation(f *testing.F) {
	f.Add([]byte{0, 0, 0, 1, 1, 0, 2, 2, 1, 9, 3, 2})
	f.Add([]byte("a direct chat, a group and a stranger walk into a bar"))
	f.Add([]byte{4, 5, 0, 4, 9, 0, 5, 6, 3, 8, 7, 0, 4, 8, 9, 13, 1, 0, 7, 12, 0, 6, 10, 2})
	log.SetOutput(io.Discard)
	people := []string{owner, robin, sam, "+15550000009"} // the last isn't approved
	texts := []string{"hi", "@dingo hi", "@dingo codex hi", "teal", "@dingo ask", "@dingo fail", "new", "@dingo new", "@dingo codex", "@dingo use default",
		"default agy", "ping", "@dingo", "", "codex", "@dingo split", "agent", "**x** --- REPLY 1", "remove " + sam, "allow " + sam + " Sam", "@dingo auth"}
	f.Fuzz(func(t *testing.T, moves []byte) {
		if len(moves) > 3*40 {
			moves = moves[:3*40]
		}
		r := newBareRig(t, t.TempDir(), nil)
		r.people.Allow(robin, "Robin")
		r.people.Allow(sam, "Sam")
		type ran struct{ chat, talk, agent string }
		var runs []ran
		where := "" // folders follow people's names, so go by the chat
		n := 0
		r.work.Ask = func(_ context.Context, _, prompt, resume string, o agents.Options) (string, string, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if resume == "" {
				n++
				resume = fmt.Sprint("S", n)
			}
			runs = append(runs, ran{where, resume, o.Agent.Cmd})
			switch {
			case strings.HasSuffix(prompt, "ask"):
				return "Which?", resume, nil
			case strings.HasSuffix(prompt, "new"):
				return "Fresh start.\nNEW SESSION", resume, nil
			case strings.HasSuffix(prompt, "fail"):
				return "", "", errors.New("failed")
			case strings.HasSuffix(prompt, "split"):
				return "a\n---\nREPLY 1\nb\n---\nREPLY 77\nc", resume, nil
			}
			return "Done.", resume, nil
		}
		var past []connect.Message
		for i := 0; i+2 < len(moves); i += 3 {
			from := people[int(moves[i])%len(people)]
			text := texts[int(moves[i+1])%len(texts)]
			m := r.msg(from, text)
			group := moves[i]/16%3 != 0
			if group {
				m = r.groupMsg(fmt.Sprint("G", moves[i]/16%3), "Web", from, text)
			}
			var same []connect.Message
			for _, p := range past {
				if p.Chat.ID == m.Chat.ID {
					same = append(same, p)
				}
			}
			if k := int(moves[i+2]); k > 0 && k%2 == 0 && len(same) > 0 {
				m = inThread(same[k/2%len(same)], m)
			}
			past = append(past, m)
			_, approved := r.people.Name(from)
			before, sent := len(runs), len(r.sent())
			where = m.Chat.ID
			r.deliver(m)
			marks := r.marksOn(m)

			switch {
			case !approved && (len(runs) > before || len(r.sent()) > sent || len(marks) > 0):
				t.Fatalf("answered %s, who isn't approved: %q", from, text)
			case len(marks) == 0 && (len(runs) > before || len(r.sent()) > sent):
				t.Fatalf("answered %q without a reaction", text)
			case len(marks) > 0 && (len(marks) != 2 || marks[0] != markSeen || len(r.sent()) == sent):
				t.Fatalf("%q got reactions %v and %d texts", text, marks, len(r.sent())-sent)
			case len(marks) == 2 && (marks[1] == markFailed) != (len(runs) > before && strings.HasSuffix(text, "fail")):
				t.Fatalf("%q ended with %s", text, marks[1])
			case len(runs) > before+1:
				t.Fatalf("%q ran %d times", text, len(runs)-before)
			case approved && !group && text != "" && len(marks) == 0:
				t.Fatalf("ignored %q in a direct chat", text)
			case group && text == "hi" && !m.InThread && len(runs) > before && i == 0:
				t.Fatal("answered chatter")
			}
		}
		if r.jobs() != 0 {
			t.Fatalf("%d messages left unanswered", r.jobs())
		}
		// A conversation stays in one chat and with one agent.
		home := map[string]ran{}
		for _, x := range runs {
			if h, ok := home[x.talk]; ok && h != x {
				t.Fatalf("%s moved from %+v to %+v", x.talk, h, x)
			}
			home[x.talk] = x
		}
		// What is saved is all there is.
		b, err := json.Marshal(r.st)
		if err != nil {
			t.Fatal(err)
		}
		var back state
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		for key, c := range r.st.Chats {
			for root, k := range c.Threads {
				if c.Talks[k] == nil {
					t.Fatalf("thread %s of %s leads nowhere", root, key)
				}
			}
			if c.Latest != "" && c.Talks[c.Latest] == nil {
				t.Fatalf("the latest session of %s is gone", key)
			}
		}
		r.tidy(time.Now().Add(365 * 24 * time.Hour))
	})
}

// FuzzBurst sends everything at once, to look for messages that get lost,
// answered twice or stuck. Most useful with -race.
func FuzzBurst(f *testing.F) {
	f.Add([]byte("everyone texts at the same time"))
	log.SetOutput(io.Discard)
	texts := []string{"hi", "codex hi", "new", "ping", "agent", "fail", "codex", "default agy"}
	f.Fuzz(func(t *testing.T, moves []byte) {
		if len(moves) > 40 {
			moves = moves[:40]
		}
		r := newBareRig(t, t.TempDir(), nil)
		r.people.Allow(robin, "Robin")
		r.work.Ask = func(_ context.Context, _, prompt, _ string, _ agents.Options) (string, string, error) {
			if strings.HasSuffix(prompt, "fail") {
				return "", "", errors.New("failed")
			}
			return "Done.", "S", nil
		}
		if len(moves)%2 == 0 {
			r.together = sameGo // quick ones are combined
		}
		var all []connect.Message
		for _, b := range moves {
			from, text := []string{owner, robin}[b&1], texts[b>>1&7]
			m := r.msg(from, text)
			if b>>4&3 != 0 {
				m = r.groupMsg(fmt.Sprint("G", b>>4&3), "Web", from, "@dingo "+text)
			}
			m.ID = fmt.Sprint(m.ID, len(all))
			m.Self = json.RawMessage(fmt.Sprintf("%q", m.ID))
			all = append(all, m)
			r.handleMsg(m)
			if b&128 != 0 {
				r.handleMsg(m) // delivered twice
			}
		}
		r.wg.Wait()
		for _, m := range all {
			if marks := r.marksOn(m); len(marks) != 2 || marks[0] != markSeen {
				t.Fatalf("%q got reactions %v", m.Text, marks)
			}
		}
		if len(r.sent()) > len(all) || (r.together == 0 && len(r.sent()) != len(all)) || r.jobs() != 0 {
			t.Fatalf("%d messages, %d answers, %d left", len(all), len(r.sent()), r.jobs())
		}
	})
}

func FuzzSignInText(f *testing.F) {
	f.Add("Open https://claude.ai/x?a=1\nPaste code here if prompted > ")
	f.Add("\x1b[94mhttps://auth.openai.com/codex/device\x1b[0m\nABCD-12345")
	f.Fuzz(func(t *testing.T, out string) {
		for _, a := range agents.All {
			signInText(a, out)
		}
	})
}
