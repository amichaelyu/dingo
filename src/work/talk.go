package work

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dingo/src/agents"
	"dingo/src/connect"
)

const heardMax = 60 // messages of a session that can still be replied to

// heard is a message in a session, by the number the agent knows it by.
type heard struct {
	N     int             `json:"n"`
	Reply json.RawMessage `json:"reply,omitempty"`
}

// Talk is one session with an agent. A chat's talks share its folder.
//
// A direct chat reads as one conversation, so it simply carries on with the
// latest talk. In a group a talk can have several threads. Replying to any message of a
// talk leads back to it.
type Talk struct {
	Agent  string    `json:"agent"`
	ID     string    `json:"id,omitempty"` // the agent's own id, once it has answered
	Used   time.Time `json:"used"`
	Named  bool      `json:"named,omitempty"`  // someone picked the agent for this talk
	By     string    `json:"by,omitempty"`     // who spoke last
	Heard  []heard   `json:"heard,omitempty"`  // its latest messages
	Rules  string    `json:"rules,omitempty"`  // which instructions it had last
	Notes  string    `json:"notes,omitempty"`  // which key details it had last, see memory.go
	Timers string    `json:"timers,omitempty"` // which reminders it had last, see reminders.go
	Offers []string  `json:"offers,omitempty"` // orders that the last answer offered, see github.go

	Account string `json:"account,omitempty"` // the agent's account it uses, or empty for this Mac's login
	Moved   bool   `json:"moved,omitempty"`   // it began on another account
}

// Hear gives a message its number in the talk.
func (t *Talk) Hear(msg connect.Message) int {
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

// DropTalks forgets the talks that weren't used since a time.
func (w *Worker) DropTalks(c *Chat, since time.Time) error {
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
func (w *Worker) talkFiles(c *Chat, t *Talk) (paths []string) {
	if t.ID == "" {
		return nil
	}
	if t.Agent == "claude" {
		for _, dir := range []string{c.Dir, c.Next} {
			if dir != "" {
				p := filepath.Join(w.projectsOf(c, t), ClaudeSlug(filepath.Join(w.Ws, dir)), t.ID)
				paths = append(paths, p, p+".jsonl")
			}
		}
		return paths
	}
	if a := agents.All[t.Agent]; a != nil {
		for _, pattern := range a.Talks {
			found, _ := filepath.Glob(filepath.Join(w.AgentHome(a.Cmd, t.Account, c.Full), strings.ReplaceAll(pattern, "{id}", t.ID)))
			paths = append(paths, found...)
		}
	}
	return paths
}
