package dingo

import (
	"bufio"
	"encoding/json"
	"log"
	"net"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dingo/src/agents"
	"dingo/src/connect"
	"dingo/src/people"
)

// The broker in vault/ has questions for the owner, such as whether it may sign in somewhere.
// Dingo texts those and catches the answers before any agent sees them.

// question is a line from the broker, see vault/src/owner.ts.
type question struct {
	Kind string `json:"kind"` // approve, ask, tell or cancel
	ID   int    `json:"id"`
	Text string `json:"text"`

	chat string // where it was asked
	at   time.Time
	from net.Conn
}

// oneTimeCode has a digit in it, so that commands such as "stop" aren't taken for one.
var oneTimeCode = regexp.MustCompile(`^[A-Za-z0-9]{1,10}([ -][A-Za-z0-9]{1,8})?$`)

// vaultAnswer returns the question that a message answers, and the answer, or nil.
func (d *dingo) vaultAnswer(msg connect.Message, text string) (*question, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.question
	if q == nil || q.chat != msg.Chat.ID || time.UnixMilli(msg.Sent).Before(q.at) {
		return nil, ""
	}
	answer := ""
	switch strings.ToLower(strings.TrimRight(text, " .!")) {
	case "yes", "y", "approve":
		answer = "yes"
	case "no", "n", "refuse":
		answer = "no"
	}
	if q.Kind == "ask" {
		if answer == "no" {
			answer = "" // no code
		} else if len(text) >= 4 && strings.ContainsAny(text, "0123456789") && oneTimeCode.MatchString(text) {
			answer = text
		} else {
			return nil, ""
		}
	} else if answer == "" {
		return nil, ""
	}
	d.question = nil
	return q, answer
}

func (q *question) answer(answer string) {
	b, _ := json.Marshal(map[string]any{"id": q.ID, "answer": answer})
	if _, err := q.from.Write(append(b, '\n')); err != nil {
		log.Printf("answering the vault: %v", err)
	}
}

// askForVault stays connected to the broker, if there is one.
func (d *dingo) askForVault() {
	for {
		if root := agents.Vault(); root != "" {
			if c, err := net.Dial("unix", filepath.Join(root, "run/owner.sock")); err == nil {
				log.Print("connected to the vault")
				d.hearVault(c)
				log.Print("the vault closed the connection")
			}
		}
		time.Sleep(5 * time.Second)
	}
}

func (d *dingo) hearVault(c net.Conn) {
	defer c.Close()
	lines := bufio.NewScanner(c)
	for lines.Scan() {
		q := &question{from: c}
		if err := json.Unmarshal(lines.Bytes(), q); err != nil {
			log.Printf("the vault: %v", err)
			break
		}
		d.askOwner(q)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.question != nil && d.question.from == c {
		d.question = nil
	}
}

func (d *dingo) askOwner(q *question) {
	d.mu.Lock()
	if q.Kind == "cancel" {
		if d.question != nil && d.question.ID == q.ID {
			d.question = nil
		}
		d.mu.Unlock()
		return
	}
	to := d.direct
	if q.Kind != "tell" && to.ID != "" {
		q.chat, q.at = to.ID, time.Now()
		d.question = q
	}
	d.mu.Unlock()
	text := q.Text
	if q.Kind == "approve" {
		text += "\n\nReply YES or NO within 5 minutes."
	}
	if to.ID != "" {
		_, err := d.client.Send(connect.Outgoing{To: to, Text: "🔐 " + text}) // as it is: a page chose some of the words
		if err == nil {
			return
		}
		log.Printf("asking for the vault: %v", err)
	}
	if q.Kind != "tell" {
		d.mu.Lock()
		if d.question == q {
			d.question = nil
		}
		d.mu.Unlock()
		q.answer("")
	}
}

// askHere remembers where the vault's questions go: the last direct chat of someone with full access.
func (d *dingo) askHere(msg connect.Message) {
	if d.full[people.HandleKey(msg.Sender)] && !msg.Chat.Group {
		d.mu.Lock()
		d.direct = msg.Chat
		d.mu.Unlock()
	}
}
