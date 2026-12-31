package connect

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test program plays the connector when it is started with this set.
const playConnector = "DINGO_TEST_CONNECTOR"

func TestMain(m *testing.M) {
	if how := os.Getenv(playConnector); how != "" {
		connectorMain(how)
		return
	}
	os.Exit(m.Run())
}

func connectorMain(how string) {
	say := func(line string) { fmt.Println(line) }
	switch how {
	case "silent death":
		os.Exit(3)
	case "future":
		say(`{"type":"ready","protocol":99,"name":"Later"}`)
	default:
		say("INFO not json")
		say(fmt.Sprintf(`{"type":"ready","protocol":%d,"name":"Test","features":["threads","reactions","contacts"]}`, protocol))
		say(`{"type":"message","message":{"id":"m1","sender":"+15550000001","text":"hi","chat":{"id":"c","address":{"a":1}},"self":{"s":1}}}`)
		say(`{"type":"message","message":{"text":"no id"}}`)
		say(`{"type":"renamed","chat":{"id":"c","title":"New"}}`)
		say(`{"type":"something new"}`)
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var r request
		if json.Unmarshal(in.Bytes(), &r) != nil {
			os.Exit(4)
		}
		switch {
		case r.Text == "die":
			os.Exit(5)
		case r.Text == "unreachable":
			say(fmt.Sprintf(`{"type":"result","call":%d,"error":"no keys","code":"unreachable"}`, r.Call))
		case r.Text == "fail":
			say(fmt.Sprintf(`{"type":"result","call":%d,"error":"nope"}`, r.Call))
		case r.Type == "fetch":
			os.WriteFile(r.Path, r.Ref, 0o600)
			say(fmt.Sprintf(`{"type":"result","call":%d}`, r.Call))
		default: // what was asked comes back as the id
			back, _ := json.Marshal(string(in.Bytes()))
			say(fmt.Sprintf(`{"type":"result","call":%d,"added":true,"id":%s}`, r.Call, back))
		}
	}
}

func connect(t *testing.T, how string, got func(*Message, *Room)) (*connector, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(playConnector, how)
	c, err := Start([]string{exe}, t.TempDir(), t.TempDir(), got)
	if c != nil {
		t.Cleanup(func() { c.in.Close(); <-c.Stopped })
	}
	return c, err
}

func TestConnector(t *testing.T) {
	msgs, names := make(chan *Message, 9), make(chan *Room, 9)
	c, err := connect(t, "normal", func(m *Message, r *Room) {
		if m != nil {
			msgs <- m
		} else {
			names <- r
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if m := <-msgs; m.ID != "m1" || string(m.Chat.Address) != `{"a":1}` || string(m.Self) != `{"s":1}` {
		t.Fatalf("got %+v", m)
	}
	if r := <-names; r.Title != "New" || len(msgs) != 0 {
		t.Fatalf("got %+v and %d more messages", r, len(msgs))
	}
	if !c.Threads() || !c.Reactions() || c.Can("typing") || c.Can("formatting") {
		t.Fatalf("features %v", c.features)
	}
	to := Room{ID: "c", Address: json.RawMessage(`{"a":1}`)}
	sent, err := c.Send(Outgoing{To: to, Text: "hello", HTML: "<b>hello</b>", Reply: json.RawMessage(`{"r":2}`)})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`"type":"send"`, `"address":{"a":1}`, `"reply":{"r":2}`, `"text":"hello"`} {
		has(t, sent, s)
	}
	if strings.Contains(sent, "html") {
		t.Fatal("sent formatting to a connector that can't use it")
	}
	if err := c.React(to, json.RawMessage(`{"s":1}`), "✅"); err != nil {
		t.Fatal(err)
	}
	if err := c.Typing(to); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Send(Outgoing{To: to, Text: "unreachable"}); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("got %v", err)
	}
	if _, err := c.Send(Outgoing{To: to, Text: "fail"}); err == nil || errors.Is(err, ErrUnreachable) {
		t.Fatalf("got %v", err)
	}
	path := filepath.Join(t.TempDir(), "f")
	if err := c.Fetch(json.RawMessage(`{"f":3}`), path); err != nil || read(t, path) != `{"f":3}` {
		t.Fatalf("fetch: %v", err)
	}
	if added, err := c.Contact("Robin", "+15550000002"); !added || err != nil {
		t.Fatalf("contact: %t %v", added, err)
	}
	// Many at once each get their own result.
	errs := make(chan error, 50)
	for i := range 50 {
		go func() {
			text := fmt.Sprintf("n%d.", i)
			id, err := c.Send(Outgoing{To: to, Text: text})
			if err == nil && !strings.Contains(id, text) {
				err = fmt.Errorf("%s got %s", text, id)
			}
			errs <- err
		}()
	}
	for range 50 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	// One that dies ends its calls at once.
	start := time.Now()
	if _, err := c.Send(Outgoing{To: to, Text: "die"}); err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("after %s: %v", time.Since(start), err)
	}
	if <-c.Stopped; c.Err == nil {
		t.Fatal("no reason for stopping")
	}
}

func TestConnectorsThatDontStart(t *testing.T) {
	for how, want := range map[string]string{"silent death": "stopped", "future": "version 99"} {
		if _, err := connect(t, how, func(*Message, *Room) {}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", how, err)
		}
	}
	if _, err := Start(nil, "", "", nil); err == nil {
		t.Error("started without a connector")
	}
}
