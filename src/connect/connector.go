// Package connect talks to the program that ties Dingo to a messaging platform.
package connect

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Dingo reaches a messaging platform through a connector: a program it starts
// and trades JSON lines with. docs/connectors.md describes the format.

const protocol = 1

// Message is something a person sent.
type Message struct {
	ID      string `json:"id"`
	Chat    Room   `json:"chat"`
	Sender  string `json:"sender"`
	Text    string `json:"text"`
	Mention string `json:"mention,omitempty"` // how the text names Dingo, if it tags Dingo
	Sent    int64  `json:"sent"`              // milliseconds since 1970

	Thread   string          `json:"thread,omitempty"`    // the message its thread hangs from
	InThread bool            `json:"in_thread,omitempty"` // it was sent as a reply there
	Reply    json.RawMessage `json:"reply,omitempty"`     // what the connector needs to answer in the thread

	Self json.RawMessage `json:"self,omitempty"` // what it needs to react to the message

	Files []File `json:"files,omitempty"`
}

// Room is where a message was sent.
type Room struct {
	ID      string          `json:"id"`
	Title   string          `json:"title,omitempty"`
	Group   bool            `json:"group,omitempty"`
	Members []string        `json:"members,omitempty"` // without Dingo
	Address json.RawMessage `json:"address,omitempty"` // what the connector needs to send there
}

type File struct {
	Name string          `json:"name"`
	Ref  json.RawMessage `json:"ref"` // what the connector needs to fetch it
}

// Location is where somebody who shares it was last seen.
type Location struct {
	Known     bool    `json:"known"` // without it there is only the share itself
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Accuracy  float64 `json:"accuracy"` // in meters
	Seen      int64   `json:"seen"`     // milliseconds since 1970
	Address   string  `json:"address"`
	Activity
}

// Activity is what somebody was doing when they were last seen, as far as their phone could tell.
type Activity struct {
	Motion     string   `json:"motion,omitempty"`      // stationary, walking, running, cycling or automotive
	Speed      *float64 `json:"speed,omitempty"`       // in meters per second
	SpeedRough bool     `json:"speed_rough,omitempty"` // worked out from two locations
}

// Business is a shop, restaurant or anything else with a name on the map.
type Business struct {
	Name      string  `json:"name"`
	Kind      string  `json:"kind,omitempty"`    // like restaurant or fitness center
	Address   string  `json:"address,omitempty"` // number and street
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// Outgoing is a text to send.
type Outgoing struct {
	To    Room
	Text  string
	HTML  string          // the same text with its formatting
	Reply json.RawMessage // set to answer in a thread
	Again bool            // this follows an errUnreachable
}

// Platform is what Dingo asks of a connector.
type Platform interface {
	Threads() bool
	// Send returns errUnreachable if trying again right away is no use. The id
	// is that of the sent message, if known.
	Send(Outgoing) (id string, err error)
	Edits() bool
	// Edit replaces a text that Send returned the id of.
	Edit(id string, o Outgoing) error
	Typing(to Room) error
	Reactions() bool
	// React puts an emoji on a message, instead of any Dingo put there before.
	React(to Room, self json.RawMessage, emoji string) error
	// Read tells the sender that their message was read.
	Read(to Room, self json.RawMessage) error
	Fetch(ref json.RawMessage, path string) error
}

var ErrUnreachable = errors.New("nobody there can be reached now")

type request struct {
	Type    string          `json:"type"`
	Call    int             `json:"call"`
	ID      string          `json:"id,omitempty"`
	Chat    *Room           `json:"chat,omitempty"`
	Text    string          `json:"text,omitempty"`
	HTML    string          `json:"html,omitempty"`
	Reply   json.RawMessage `json:"reply,omitempty"`
	Again   bool            `json:"again,omitempty"`
	Ref     json.RawMessage `json:"ref,omitempty"`
	Path    string          `json:"path,omitempty"`
	Self    json.RawMessage `json:"self,omitempty"`
	Emoji   string          `json:"emoji,omitempty"`
	Contact string          `json:"contact,omitempty"`
	Name    string          `json:"name,omitempty"`

	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
}

type event struct {
	Type     string   `json:"type"`
	Protocol int      `json:"protocol"`
	Name     string   `json:"name"`
	Features []string `json:"features"`
	Message  *Message `json:"message"`
	Chat     *Room    `json:"chat"`

	Call  int    `json:"call"`
	Error string `json:"error"`
	Code  string `json:"code"`
	Added bool   `json:"added"`
	ID    string `json:"id"`

	Locations []Location `json:"locations"`
	Nearby    []Business `json:"nearby"`
}

// connector is a running one.
type connector struct {
	features []string
	in       io.WriteCloser
	mu       sync.Mutex // guards the rest, and writing
	calls    int
	waiting  map[int]chan event
	located  func(Location) // see Track
	Stopped  chan struct{}  // closed when it has exited
	Err      error          // why, once stopped
}

// Start runs a connector and waits until it is connected. It calls
// got for each message and each renamed chat.
func Start(command []string, root, data string, got func(*Message, *Room)) (*connector, error) {
	if len(command) == 0 {
		return nil, errors.New("config.yaml: connector needs the program that connects Dingo to a messaging platform")
	}
	path := command[0]
	if strings.Contains(path, "/") && !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	cmd := exec.Command(path, command[1:]...)
	cmd.Dir, cmd.Stderr = data, os.Stderr
	cmd.Env = append(os.Environ(), "DINGO_DATA="+data)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting the connector: %w", err)
	}
	c := &connector{in: in, waiting: map[int]chan event{}, Stopped: make(chan struct{})}
	ready := make(chan event, 1)
	go func() {
		lines := bufio.NewReader(out)
		for {
			line, err := lines.ReadBytes('\n')
			if len(line) > 1 {
				c.receive(line, ready, got)
			}
			if err != nil {
				break
			}
		}
		if c.Err = cmd.Wait(); c.Err == nil {
			c.Err = errors.New("it ended")
		}
		close(c.Stopped)
	}()
	select {
	case e := <-ready:
		if e.Protocol != protocol {
			in.Close()
			return nil, fmt.Errorf("the connector speaks version %d of the protocol, not %d", e.Protocol, protocol)
		}
		c.features = e.Features
		log.Printf("connected through %s", e.Name)
		return c, nil
	case <-c.Stopped:
		return nil, fmt.Errorf("the connector stopped: %w", c.Err)
	case <-time.After(2 * time.Minute):
		in.Close()
		return nil, errors.New("the connector didn't get ready")
	}
}

func (c *connector) receive(line []byte, ready chan event, got func(*Message, *Room)) {
	var e event
	if err := json.Unmarshal(line, &e); err != nil {
		log.Printf("unreadable line from the connector: %v", err)
		return
	}
	switch {
	case e.Type == "ready":
		select {
		case ready <- e:
		default:
		}
	case e.Type == "message" && e.Message != nil && e.Message.ID != "" && e.Message.Chat.ID != "":
		got(e.Message, nil)
	case e.Type == "renamed" && e.Chat != nil:
		got(nil, e.Chat)
	case e.Type == "location":
		c.mu.Lock()
		got := c.located
		c.mu.Unlock()
		for _, at := range e.Locations {
			if got != nil {
				got(at)
			}
		}
	case e.Type == "result":
		c.mu.Lock()
		wait := c.waiting[e.Call]
		delete(c.waiting, e.Call)
		c.mu.Unlock()
		if wait != nil {
			wait <- e
		}
	default:
		log.Printf("the connector sent something unknown: %q", e.Type)
	}
}

func (c *connector) call(r request, limit time.Duration) (event, error) {
	wait := make(chan event, 1)
	c.mu.Lock()
	c.calls++
	r.Call = c.calls
	c.waiting[r.Call] = wait
	b, err := json.Marshal(r)
	if err == nil {
		_, err = c.in.Write(append(b, '\n'))
	}
	c.mu.Unlock()
	if err == nil {
		select {
		case e := <-wait:
			switch {
			case e.Code == "unreachable":
				return e, fmt.Errorf("%w: %s", ErrUnreachable, e.Error)
			case e.Error != "":
				return e, errors.New(e.Error)
			}
			return e, nil
		case <-c.Stopped:
			err = errors.New("the connector has stopped")
		case <-time.After(limit):
			err = fmt.Errorf("the connector didn't answer within %s", limit)
		}
	}
	c.mu.Lock()
	delete(c.waiting, r.Call)
	c.mu.Unlock()
	return event{}, err
}

func (c *connector) Can(feature string) bool { return slices.Contains(c.features, feature) }

func (c *connector) Threads() bool { return c.Can("threads") }

func (c *connector) Send(o Outgoing) (string, error) {
	r := request{Type: "send", Chat: &o.To, Text: o.Text, Reply: o.Reply, Again: o.Again}
	if c.Can("formatting") {
		r.HTML = o.HTML
	}
	e, err := c.call(r, 3*time.Minute)
	return e.ID, err
}

// Direct returns the direct chat with someone, who may never have written to Dingo.
func (c *connector) Direct(handle string) (Room, error) {
	e, err := c.call(request{Type: "direct", Contact: handle}, time.Minute)
	if err == nil && (e.Chat == nil || e.Chat.ID == "") {
		err = errors.New("the connector didn't say which chat")
	}
	if err != nil {
		return Room{}, err
	}
	return *e.Chat, nil
}

func (c *connector) Edits() bool { return c.Can("edits") }

func (c *connector) Edit(id string, o Outgoing) error {
	r := request{Type: "edit", ID: id, Chat: &o.To, Text: o.Text}
	if c.Can("formatting") {
		r.HTML = o.HTML
	}
	_, err := c.call(r, 3*time.Minute)
	return err
}

func (c *connector) Typing(to Room) error {
	if !c.Can("typing") {
		return nil
	}
	_, err := c.call(request{Type: "typing", Chat: &to}, time.Minute)
	return err
}

func (c *connector) Reactions() bool { return c.Can("reactions") }

func (c *connector) React(to Room, self json.RawMessage, emoji string) error {
	_, err := c.call(request{Type: "react", Chat: &to, Self: self, Emoji: emoji}, time.Minute)
	return err
}

func (c *connector) Read(to Room, self json.RawMessage) error {
	if !c.Can("receipts") {
		return nil
	}
	_, err := c.call(request{Type: "read", Chat: &to, Self: self}, time.Minute)
	return err
}

func (c *connector) Fetch(ref json.RawMessage, path string) error {
	_, err := c.call(request{Type: "fetch", Ref: ref, Path: path}, 5*time.Minute)
	return err
}

// Locate asks where someone was last seen. It returns nothing if they don't share that.
func (c *connector) Locate(handle string) ([]Location, error) {
	e, err := c.call(request{Type: "locations", Contact: handle}, 6*time.Minute)
	return e.Locations, err
}

// Track calls got with each new location of someone from now on, in place of anybody it did
// that for before. Without a handle it stops. It reports whether they share their location.
func (c *connector) Track(handle string, got func(Location)) (bool, error) {
	c.mu.Lock()
	c.located = got
	c.mu.Unlock()
	e, err := c.call(request{Type: "track", Contact: handle}, 6*time.Minute)
	return len(e.Locations) > 0, err
}

// Nearby returns the businesses around a place. Only with the feature "nearby".
func (c *connector) Nearby(latitude, longitude float64) ([]Business, error) {
	e, err := c.call(request{Type: "nearby", Latitude: &latitude, Longitude: &longitude}, time.Minute)
	return e.Nearby, err
}

// Contact adds someone to the platform's address book and reports whether they
// were new to it.
func (c *connector) Contact(name, handle string) (bool, error) {
	e, err := c.call(request{Type: "contact", Contact: handle, Name: name}, 90*time.Second)
	return e.Added, err
}
