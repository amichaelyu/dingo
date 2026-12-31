package dingo

import (
	"strings"
	"time"

	"github.com/amichaelyu/dingo/src/agents"
	"github.com/amichaelyu/dingo/src/connect"
	"github.com/amichaelyu/dingo/src/people"
	"github.com/amichaelyu/dingo/src/work"
)

const (
	// Someone who tags Dingo again this soon is still on about the same thing.
	sameTopic = 30 * time.Minute
	// How long Dingo waits for the answer to a question it asked in a group.
	answerSoon = 10 * time.Minute
	// Work that takes longer gets a remark that it is under way.
	quietFor = 5 * time.Second
)

// askedBy is a question that Dingo asked in a group.
type askedBy struct {
	talk, to string
	at       time.Time
}

// answers returns the talk that a message in a group answers a question of, if
// it is the next thing said there and comes from the person who was asked.
func (d *dingo) answers(msg connect.Message, tagged bool) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	q, ok := d.asked[msg.Chat.ID]
	delete(d.asked, msg.Chat.ID)
	if ok && !tagged && !msg.InThread && people.HandleKey(msg.Sender) == q.to && time.Since(q.at) < answerSoon {
		return q.talk
	}
	return ""
}

// inTalk reports whether a message is in the thread of a talk.
func (d *dingo) inTalk(key string, msg connect.Message) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.st.Chats[key]
	return msg.InThread && c != nil && c.Talks[c.Threads[msg.Thread]] != nil
}

// pickTalk finds the talk a message belongs to, or starts one. Naming an agent
// starts one, unless it is the agent of the thread the message is in.
func (d *dingo) pickTalk(c *work.Chat, j *job, named *agents.Agent) (key string, fresh bool) {
	msg, sender := j.Msg, people.HandleKey(j.Msg.Sender)
	key = j.Talk
	if key == "" && (msg.InThread || c.Threads[msg.ID] != "") { // the second is after a restart
		key = c.Threads[msg.Thread]
	}
	if key == "" && named == nil && !msg.InThread {
		key = d.current(c, msg.Chat.Group, sender)
	}
	if t := c.Talks[key]; t == nil || (named != nil && named.Cmd != t.Agent) {
		picked := named != nil
		if !picked {
			named = d.agentFor(c)
		}
		key, fresh = msg.ID, true
		if c.Talks == nil {
			c.Talks = map[string]*work.Talk{}
		}
		c.Talks[key] = &work.Talk{Agent: named.Cmd, Named: picked}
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
func (d *dingo) current(c *work.Chat, group bool, sender string) (key string) {
	ours := func(t *work.Talk) bool { return t.Named || t.Agent == d.agentFor(c).Cmd } // or Michael changed the agent since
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
func (d *dingo) startOver(key string, c *work.Chat, group bool, sender string) string {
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
func (d *dingo) agentFor(c *work.Chat) *agents.Agent {
	if a := agents.All[c.Choice]; a != nil {
		return a
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if a := agents.All[d.st.Default]; a != nil {
		return a
	}
	return agents.All[agents.DefaultAgent]
}

// agentCommand recognizes Michael's texts about agents: "codex" alone, "use
// codex" and "use default" for this chat, "default codex" for every chat,
// "login codex", and "agent".
func agentCommand(text string) (verb string, a *agents.Agent) {
	f := strings.Fields(strings.ToLower(text))
	if len(f) == 3 && f[0] == "switch" && f[1] == "to" {
		f = []string{"use", f[2]}
	}
	switch len(f) {
	case 1:
		if a := agents.Named(f[0]); a != nil {
			return "use", a
		}
		if f[0] == "agent" || f[0] == "agents" || f[0] == "default" {
			return "agent", nil
		}
	case 2:
		a := agents.Named(f[1])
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
func (d *dingo) useAgent(key string, c *work.Chat, a *agents.Agent) string {
	c.Choice, c.Latest = "", "" // so the next message starts a session with it
	for _, t := range c.Talks {
		t.By = ""
	}
	if a != nil {
		c.Choice = a.Cmd
	}
	d.publish(key, c)
	reply := "Too easy. 🐾 New sessions in this chat use " + d.agentFor(c).Name + " now"
	if a == nil {
		reply += ", the default"
	}
	return reply + "."
}

func (d *dingo) setDefault(a *agents.Agent) string {
	d.mu.Lock()
	d.st.Default = a.Cmd
	d.mu.Unlock()
	d.saveState()
	return "Too easy. 🐾 New sessions use " + a.Name + " now, except in chats with their own setting."
}

func (d *dingo) whichAgent(c *work.Chat) string {
	reply := "This chat uses " + d.agentFor(c).Name
	if agents.All[c.Choice] == nil {
		reply += ", the default"
	}
	return reply + ". Start a message with claude, codex or agy to pick one for a new session."
}
