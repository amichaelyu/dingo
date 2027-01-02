package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// afterAnswer is how long Claude may take to end once it has answered. It waits
// for commands it left in the background, and those can hang forever.
var afterAnswer = 30 * time.Second

// resultLine reads what Claude prints, an event per line, and keeps the last
// result. If Claude doesn't end soon after one, it is stopped.
type resultLine struct {
	cmd    *exec.Cmd
	mu     sync.Mutex
	line   []byte // not complete yet
	result []byte
	last   []byte // the last complete line, to show when there is no result
	timer  *time.Timer

	// closed is for a request that may have no tools. Claude Code updates itself, so what it
	// says it has is checked too, before the model gets to answer.
	closed, sealed, opened bool
}

var errOpen = errors.New("claude: it may have had tools, so its answer doesn't count")

func (r *resultLine) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.line = append(r.line, p...)
	for {
		i := bytes.IndexByte(r.line, '\n')
		if i < 0 {
			return len(p), nil
		}
		r.take(bytes.Clone(r.line[:i]))
		r.line = r.line[i+1:]
	}
}

func (r *resultLine) take(line []byte) {
	if len(bytes.TrimSpace(line)) == 0 {
		return
	}
	r.last = line
	if r.closed && !r.sealed && !r.opened {
		if r.sealed = hasNothing(line); !r.sealed {
			r.opened = true
			r.cmd.Process.Kill()
			return
		}
	}
	if !bytes.Contains(line, []byte(`"type":"result"`)) || !isResult(line) {
		return
	}
	r.result = line
	if r.timer == nil {
		r.timer = time.AfterFunc(afterAnswer, func() {
			r.cmd.Process.Signal(syscall.SIGTERM) // it then stops its commands
			time.Sleep(5 * time.Second)
			r.cmd.Process.Kill() // does nothing if it has ended
		})
	}
}

// done returns the result, once the program has ended.
func (r *resultLine) done() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
	}
	r.take(r.line)
	if r.timer != nil {
		r.timer.Stop()
	}
	if r.result != nil {
		return r.result
	}
	return r.last
}

// hasNothing reports whether a line is Claude's first, and says that it has no tools or
// MCP servers.
func hasNothing(line []byte) bool {
	var e struct {
		Subtype string             `json:"subtype"`
		Tools   *[]json.RawMessage `json:"tools"`
		Servers *[]json.RawMessage `json:"mcp_servers"`
	}
	return json.Unmarshal(line, &e) == nil && e.Subtype == "init" && e.Tools != nil && len(*e.Tools) == 0 && e.Servers != nil && len(*e.Servers) == 0
}

func isResult(line []byte) bool {
	var e struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(line, &e) == nil && e.Type == "result"
}
