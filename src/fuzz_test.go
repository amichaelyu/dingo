package dingo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Run one with: go test -run '^$' -fuzz FuzzRender -fuzztime 30s

func FuzzRender(f *testing.F) {
	for _, s := range []string{"**a** *b* ~~c~~ `d` _e_", "[x](https://a.b/c_d)", "- a\n# b\n```\nc\n```", "***a***", "**a *b** c*", "5*3*2 https://x.y/*z*", "<b>&amp;", "\x00\xff*"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		plain, markup := render(s)
		if utf8.ValidString(s) && visible(markup) != plain && !strings.Contains(plain, "\r") {
			t.Fatalf("the HTML shows %q, the text %q", visible(markup), plain)
		}
		if len(plain) > 4*len(s)+8 {
			t.Fatalf("%d bytes became %d", len(s), len(plain))
		}
		if strings.ContainsAny(tags.ReplaceAllString(strings.ReplaceAll(markup, "<br>", ""), ""), "<>") {
			t.Fatalf("a stray tag in %q", markup)
		}
		for _, tag := range []string{"b", "i", "s"} {
			if strings.Count(markup, "<"+tag+">") != strings.Count(markup, "</"+tag+">") {
				t.Fatalf("unbalanced %q", markup)
			}
		}
	})
}

func FuzzSplitAnswer(f *testing.F) {
	for _, s := range []string{"a\n---\nb", "REPLY 3\nhi", "REPLY 99999999999999999999: x", "---\n---", "REPLY 1", " --- "} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		parts := splitAnswer(s)
		if len(parts) > maxTexts {
			t.Fatalf("%d texts", len(parts))
		}
		for _, p := range parts {
			if strings.TrimSpace(p.text) == "" || !strings.Contains(s, p.text) || p.to < 0 {
				t.Fatalf("part %+v", p)
			}
		}
	})
}

func FuzzOrders(f *testing.F) {
	for _, s := range []string{"ok\nMERGE", "PR: a\nb\n\nc\nCOMMIT: x", "CLOSE a/b #1", "LOOK: x", "ISSUE: a\nISSUE: b", "DELETE BRANCH: ../x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		text, orders := takeOrders(s)
		if _, again := takeOrders(text); len(again) > 0 {
			t.Fatalf("left %+v in %q", again, text)
		}
		for _, o := range orders {
			if o.verb == "" || o.number < 0 || strings.Contains(o.text, "\n") || (o.repo != "" && repoKey(o.repo) != o.repo) {
				t.Fatalf("order %+v", o)
			}
		}
	})
}

func FuzzHandles(f *testing.F) {
	for _, s := range []string{"+1 (555) 000-0002", "5550000002", "Robin@Example.com", "mailto:a@b", "slack:U1", "tel:+44 20 7946 0958", "+", ":", "a:"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if k := handleKey(s); k != "" && handleKey(k) != k {
			t.Fatalf("%q becomes %q, which becomes %q", s, k, handleKey(k))
		}
	})
}

func FuzzNames(f *testing.F) {
	for _, s := range []string{"../x", "a/b", "..", ".", "Book Club.🤑‼️🌟", "\x00", "https://github.com/A/b.git", "a/..", "x\u202e"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if n := folderName(s); n == "" || n == "." || n == ".." || strings.ContainsAny(n, "/\\\x00") || strings.HasPrefix(n, ".") || !filepath.IsLocal(n) {
			t.Fatalf("folder %q from %q", n, s)
		}
		if k := repoKey(s); k != "" && (!filepath.IsLocal(k) || strings.Count(k, "/") != 1 || repoKey(k) != k) {
			t.Fatalf("repo %q from %q", k, s)
		}
	})
}

func FuzzAgentAnswers(f *testing.F) {
	for _, s := range []string{`{"result":"a","session_id":"b"}`, `{"type":"turn.completed"}`, `{"status":"SUCCESS"}`, "null", "[]", "{", `{"type":"item.completed","item":null}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, out []byte) {
		for name, a := range agents {
			if text, _, err := a.answer(out); err != nil && text != "" {
				t.Fatalf("%s: both an answer and %v", name, err)
			}
			signInText(a, string(out))
		}
	})
}

func FuzzConnectorLines(f *testing.F) {
	for _, s := range []string{`{"type":"ready"}`, `{"type":"message","message":{"id":"a","chat":{"id":"b"}}}`, `{"type":"result","call":1}`, `{"type":"renamed","chat":{}}`, `null`, `{"type":"message","message":null}`} {
		f.Add([]byte(s))
	}
	log.SetOutput(io.Discard)
	f.Fuzz(func(t *testing.T, line []byte) {
		c := &connector{waiting: map[int]chan event{1: make(chan event, 1)}}
		c.receive(line, make(chan event, 1), func(m *message, r *room) {
			if (m == nil) == (r == nil) || (m != nil && (m.ID == "" || m.Chat.ID == "")) {
				t.Fatalf("passed on %+v %+v", m, r)
			}
		})
	})
}

func FuzzPublic(f *testing.F) {
	f.Add([]byte{192, 168, 0, 3})
	f.Add(netip.MustParseAddr("64:ff9b::c0a8:102").AsSlice())
	private := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("169.254.0.0/16")}
	f.Fuzz(func(t *testing.T, b []byte) {
		a, ok := netip.AddrFromSlice(b)
		if !ok || !a.Is4() {
			return
		}
		v4 := a.As4()
		inside := slices.ContainsFunc(private, func(p netip.Prefix) bool { return p.Contains(a) })
		mapped := [16]byte{10: 0xff, 11: 0xff, 12: v4[0], 13: v4[1], 14: v4[2], 15: v4[3]}
		nat := [16]byte{0: 0, 1: 0x64, 2: 0xff, 3: 0x9b, 12: v4[0], 13: v4[1], 14: v4[2], 15: v4[3]}
		sixTo4 := [16]byte{0: 0x20, 1: 0x02, 2: v4[0], 3: v4[1], 4: v4[2], 5: v4[3]}
		if inside && (public(a) || public(netip.AddrFrom16(mapped))) {
			t.Fatalf("%s counts as public", a)
		}
		if public(netip.AddrFrom16(nat)) || public(netip.AddrFrom16(sixTo4)) {
			t.Fatalf("a way around for %s", a)
		}
	})
}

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
		r.people.allow(robin, "Robin")
		r.people.allow(sam, "Sam")
		type ran struct{ chat, talk, agent string }
		var runs []ran
		where := "" // folders follow people's names, so go by the chat
		n := 0
		r.work.ask = func(_ context.Context, _, prompt, resume string, o options) (string, string, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if resume == "" {
				n++
				resume = fmt.Sprint("S", n)
			}
			runs = append(runs, ran{where, resume, o.agent.cmd})
			switch {
			case strings.HasSuffix(prompt, "ask"):
				return "Which?", resume, nil
			case strings.HasSuffix(prompt, "fail"):
				return "", "", errors.New("failed")
			case strings.HasSuffix(prompt, "split"):
				return "a\n---\nREPLY 1\nb\n---\nREPLY 77\nc", resume, nil
			}
			return "Done.", resume, nil
		}
		var past []message
		for i := 0; i+2 < len(moves); i += 3 {
			from := people[int(moves[i])%len(people)]
			text := texts[int(moves[i+1])%len(texts)]
			m := r.msg(from, text)
			group := moves[i]/16%3 != 0
			if group {
				m = r.groupMsg(fmt.Sprint("G", moves[i]/16%3), "Web", from, text)
			}
			var same []message
			for _, p := range past {
				if p.Chat.ID == m.Chat.ID {
					same = append(same, p)
				}
			}
			if k := int(moves[i+2]); k > 0 && k%2 == 0 && len(same) > 0 {
				m = inThread(same[k/2%len(same)], m)
			}
			past = append(past, m)
			_, approved := r.people.name(from)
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
		r.people.allow(robin, "Robin")
		r.work.ask = func(_ context.Context, _, prompt, _ string, _ options) (string, string, error) {
			if strings.HasSuffix(prompt, "fail") {
				return "", "", errors.New("failed")
			}
			return "Done.", "S", nil
		}
		if len(moves)%2 == 0 {
			r.together = sameGo // quick ones are combined
		}
		var all []message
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
