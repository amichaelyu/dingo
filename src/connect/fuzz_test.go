package connect

import (
	"io"
	"log"
	"testing"
)

func FuzzConnectorLines(f *testing.F) {
	for _, s := range []string{`{"type":"ready"}`, `{"type":"message","message":{"id":"a","chat":{"id":"b"}}}`, `{"type":"result","call":1}`, `{"type":"renamed","chat":{}}`, `null`, `{"type":"message","message":null}`} {
		f.Add([]byte(s))
	}
	log.SetOutput(io.Discard)
	f.Fuzz(func(t *testing.T, line []byte) {
		c := &connector{waiting: map[int]chan event{1: make(chan event, 1)}}
		c.receive(line, make(chan event, 1), func(m *Message, r *Room) {
			if (m == nil) == (r == nil) || (m != nil && (m.ID == "" || m.Chat.ID == "")) {
				t.Fatalf("passed on %+v %+v", m, r)
			}
		})
	})
}
