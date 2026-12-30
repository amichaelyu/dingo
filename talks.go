package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// talk is one conversation with an agent. Each has its own thread, where the
// platform has them: whatever is said there goes to it, without an @. A chat's talks share its folder.
type talk struct {
	Agent string    `json:"agent"`
	ID    string    `json:"id,omitempty"` // the agent's own id, once it has answered
	Used  time.Time `json:"used"`

	Named bool `json:"named,omitempty"` // someone picked the agent for this talk
}

// inTalk reports whether a message is in the thread of a talk.
func (d *dingo) inTalk(key string, msg message) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.st.Chats[key]
	return msg.InThread && c != nil && c.Talks[c.Threads[msg.Thread]] != nil
}

// pickTalk finds the talk a message belongs to, or starts one. In a thread that
// is the thread's. In direct messages, and where there are no threads, it is the
// latest one. Naming an agent
// that isn't already the thread's starts a new one.
func (d *dingo) pickTalk(c *chat, msg message, named *agent) (key string, fresh bool) {
	threads := d.client.Threads()
	if threads {
		key = c.Threads[msg.Thread]
	}
	if key == "" && named == nil && (!threads || (!msg.InThread && !msg.Chat.Group)) {
		if key = c.Latest; c.Talks[key] != nil && !c.Talks[key].Named && c.Talks[key].Agent != d.agentFor(c).cmd {
			key = "" // Michael has changed the agent since
		}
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
	}
	if c.Threads == nil {
		c.Threads = map[string]string{}
	}
	c.Talks[key].Used, c.Latest = time.Now(), key
	if msg.Thread != "" {
		c.Threads[msg.Thread] = key
	}
	return key, fresh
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
