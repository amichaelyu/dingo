package dingo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	// Someone who tags Dingo again this soon is still on about the same thing.
	sameTopic = 30 * time.Minute
	// How long Dingo waits for the answer to a question it asked in a group.
	answerSoon = 10 * time.Minute
	// Work that takes longer gets a remark that it is under way.
	quietFor = 5 * time.Second
)

// talk is one session with an agent. A chat's talks share its folder.
//
// A direct chat reads as one conversation, so it simply carries on with the
// latest talk. In a group each talk has a thread. Replying to any message of a
// talk leads back to it.
type talk struct {
	Agent  string          `json:"agent"`
	ID     string          `json:"id,omitempty"` // the agent's own id, once it has answered
	Used   time.Time       `json:"used"`
	Named  bool            `json:"named,omitempty"`  // someone picked the agent for this talk
	By     string          `json:"by,omitempty"`     // who spoke last
	Under  json.RawMessage `json:"under,omitempty"`  // its thread, as the connector gave it
	Heard  []heard         `json:"heard,omitempty"`  // its latest messages
	Rules  string          `json:"rules,omitempty"`  // which instructions it had last
	Notes  string          `json:"notes,omitempty"`  // which key details it had last, see memory.go
	Offers []string        `json:"offers,omitempty"` // orders that the last answer offered, see github.go
}

// askedBy is a question that Dingo asked in a group.
type askedBy struct {
	talk, to string
	at       time.Time
}

// hear gives a message its number in the talk.
func (t *talk) hear(msg message) int {
	n := 1
	if len(t.Heard) > 0 {
		n = t.Heard[len(t.Heard)-1].N + 1
	}
	t.Heard = append(t.Heard, heard{N: n, Reply: msg.Reply})
	if len(t.Heard) > heardMax {
		t.Heard = slices.Clone(t.Heard[len(t.Heard)-heardMax:])
	}
	return n
}

// asks reports whether a reply ends with a question.
func asks(reply string) bool {
	i := strings.LastIndex(reply, "?")
	return i >= 0 && !strings.ContainsFunc(reply[i:], func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

// answers returns the talk that a message in a group answers a question of, if
// it is the next thing said there and comes from the person who was asked.
func (d *dingo) answers(msg message, tagged bool) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	q, ok := d.asked[msg.Chat.ID]
	delete(d.asked, msg.Chat.ID)
	if ok && !tagged && !msg.InThread && handleKey(msg.Sender) == q.to && time.Since(q.at) < answerSoon {
		return q.talk
	}
	return ""
}

// inTalk reports whether a message is in the thread of a talk.
func (d *dingo) inTalk(key string, msg message) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.st.Chats[key]
	return msg.InThread && c != nil && c.Talks[c.Threads[msg.Thread]] != nil
}

// pickTalk finds the talk a message belongs to, or starts one. Naming an agent
// starts one, unless it is the agent of the thread the message is in.
func (d *dingo) pickTalk(c *chat, j *job, named *agent) (key string, fresh bool) {
	msg, sender := j.Msg, handleKey(j.Msg.Sender)
	key = j.Talk
	if key == "" && (msg.InThread || c.Threads[msg.ID] != "") { // the second is after a restart
		key = c.Threads[msg.Thread]
	}
	if key == "" && named == nil && !msg.InThread {
		key = d.current(c, msg.Chat.Group, sender)
	}
	if t := c.Talks[key]; t == nil || (named != nil && named.cmd != t.Agent) {
		picked := named != nil
		if !picked {
			named = d.agentFor(c)
		}
		key, fresh = msg.ID, true
		if c.Talks == nil {
			c.Talks = map[string]*talk{}
		}
		c.Talks[key] = &talk{Agent: named.cmd, Named: picked}
		if msg.Chat.Group || msg.InThread {
			c.Talks[key].Under = msg.Reply
		}
	}
	if c.Threads == nil {
		c.Threads = map[string]string{}
	}
	t := c.Talks[key]
	t.Used, t.By, c.Latest = time.Now(), sender, key
	c.Threads[msg.ID] = key
	if msg.Thread != "" {
		c.Threads[msg.Thread] = key
	}
	j.Talk, j.Under = key, nil
	switch {
	case msg.InThread:
		j.Under = msg.Reply
	case msg.Chat.Group:
		j.Under = t.Under // also when they spoke outside it, to keep it together
	}
	return key, fresh
}

// current is the talk that a message outside a thread carries on with.
func (d *dingo) current(c *chat, group bool, sender string) (key string) {
	ours := func(t *talk) bool { return t.Named || t.Agent == d.agentFor(c).cmd } // or Michael changed the agent since
	if !group {
		if t := c.Talks[c.Latest]; t != nil && ours(t) {
			return c.Latest
		}
		return ""
	}
	var last time.Time
	for k, t := range c.Talks {
		if t.By == sender && ours(t) && time.Since(t.Used) < sameTopic && t.Used.After(last) {
			key, last = k, t.Used
		}
	}
	return key
}

// startOver makes someone's next message start a new talk.
func (d *dingo) startOver(key string, c *chat, group bool, sender string) string {
	if group {
		for _, t := range c.Talks {
			if t.By == sender {
				t.By = ""
			}
		}
	} else {
		c.Latest = ""
	}
	d.publish(key, c)
	return "Fresh start. 🐾 What's next?"
}

// agentFor is the agent for a chat's new talks.
func (d *dingo) agentFor(c *chat) *agent {
	if a := agents[c.Choice]; a != nil {
		return a
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if a := agents[d.st.Default]; a != nil {
		return a
	}
	return agents[defaultAgent]
}

// dropTalks forgets the talks that weren't used since a time.
func (w *worker) dropTalks(c *chat, since time.Time) error {
	for key, t := range c.Talks {
		if key == c.Latest || t.Used.After(since) {
			continue
		}
		for _, p := range w.talkFiles(c, t) {
			if err := os.RemoveAll(p); err != nil {
				return err
			}
		}
		delete(c.Talks, key)
	}
	for root, key := range c.Threads {
		if c.Talks[key] == nil {
			delete(c.Threads, root)
		}
	}
	return nil
}

// talkFiles lists the files of a conversation.
func (w *worker) talkFiles(c *chat, t *talk) (paths []string) {
	if t.ID == "" {
		return nil
	}
	if t.Agent == "claude" {
		for _, dir := range []string{c.Dir, c.Next} {
			if dir != "" {
				p := filepath.Join(w.projectsOf(c), claudeSlug(filepath.Join(w.ws, dir)), t.ID)
				paths = append(paths, p, p+".jsonl")
			}
		}
		return paths
	}
	if a := agents[t.Agent]; a != nil {
		for _, pattern := range a.talks {
			found, _ := filepath.Glob(filepath.Join(w.agentHome(a.cmd, c.Full), strings.ReplaceAll(pattern, "{id}", t.ID)))
			paths = append(paths, found...)
		}
	}
	return paths
}

// agentCommand recognizes Michael's texts about agents: "codex" alone, "use
// codex" and "use default" for this chat, "default codex" for every chat,
// "login codex", and "agent".
func agentCommand(text string) (verb string, a *agent) {
	f := strings.Fields(strings.ToLower(text))
	if len(f) == 3 && f[0] == "switch" && f[1] == "to" {
		f = []string{"use", f[2]}
	}
	switch len(f) {
	case 1:
		if a := agentNamed(f[0]); a != nil {
			return "use", a
		}
		if f[0] == "agent" || f[0] == "agents" || f[0] == "default" {
			return "agent", nil
		}
	case 2:
		a := agentNamed(f[1])
		if f[0] == "use" && f[1] == "default" {
			return "use", nil
		}
		if a != nil && (f[0] == "use" || f[0] == "default" || f[0] == "login") {
			return f[0], a
		}
	}
	return "", nil
}

// useAgent sets a chat's agent, or goes back to the default if a is nil.
func (d *dingo) useAgent(key string, c *chat, a *agent) string {
	c.Choice, c.Latest = "", "" // so the next message starts a session with it
	for _, t := range c.Talks {
		t.By = ""
	}
	if a != nil {
		c.Choice = a.cmd
	}
	d.publish(key, c)
	reply := "Too easy. 🐾 New sessions in this chat use " + d.agentFor(c).name + " now"
	if a == nil {
		reply += ", the default"
	}
	return reply + "."
}

func (d *dingo) setDefault(a *agent) string {
	d.mu.Lock()
	d.st.Default = a.cmd
	d.mu.Unlock()
	d.saveState()
	return "Too easy. 🐾 New sessions use " + a.name + " now, except in chats with their own setting."
}

func (d *dingo) whichAgent(c *chat) string {
	reply := "This chat uses " + d.agentFor(c).name
	if agents[c.Choice] == nil {
		reply += ", the default"
	}
	return reply + ". Start a message with claude, codex or agy to pick one for a new session."
}
