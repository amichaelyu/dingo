package agents

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// Some ChatGPT workspaces don't let Codex run without its own sandbox. It says so
// before it starts and carries on read-only, so with full access Dingo stops it
// there and lets it write in its folder instead. Personal accounts get full
// access. Without full access both use Codex's own sandbox.

var errHeld = errors.New("this account keeps Codex in its sandbox")

// held has, by login folder, when the login was written that turned out to be
// restricted. Another account is another login.
var held sync.Map

func codexLogin(home string) time.Time {
	info, err := os.Stat(filepath.Join(home, "auth.json"))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func holdCodex(home string) { held.Store(home, codexLogin(home)) }

func codexIsHeld(home string) bool {
	at, ok := held.Load(home)
	return ok && at.(time.Time).Equal(codexLogin(home))
}

// heldWatch keeps what Codex prints, and stops it if it says that it can't have
// full access. That comes before the model is asked anything.
type heldWatch struct {
	cmd  *exec.Cmd
	out  bytes.Buffer
	read int // how much of out has been looked at
	held bool
}

func (h *heldWatch) Write(p []byte) (int, error) {
	h.out.Write(p)
	for !h.held {
		line, _, ok := bytes.Cut(h.out.Bytes()[h.read:], []byte("\n"))
		if !ok {
			break
		}
		h.read += len(line) + 1
		if bytes.Contains(line, []byte(`"type":"error"`)) && bytes.Contains(line, []byte("`permission_profile` is disallowed by requirements")) {
			h.held = true
			h.cmd.Process.Kill()
		}
	}
	return len(p), nil
}
