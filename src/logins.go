package dingo

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Everything runs on Michael's subscriptions, with the logins of this Mac.
// Antigravity's is in the Keychain, which the sandbox can't open, so chats
// without full access have a second one in data/logins/agy. Claude's is too, but
// Dingo passes that on, see pass.go. Michael signs in by texting "login" and an
// agent.

// pending is a sign-in that is waiting for Michael.
type pending struct {
	agent  *agent
	stdin  io.WriteCloser
	cancel context.CancelFunc
}

// signInCode returns the sign-in that a message is the code for, or nil.
func (d *dingo) signInCode(text string) *pending {
	if len(text) < 20 || strings.ContainsAny(text, " \n\t") {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.login != nil && d.login.agent.cmd != "codex" { // that one takes no code
		return d.login
	}
	return nil
}

func (d *dingo) signIn(j *job, a *agent) {
	if _, err := agentPath(a); err != nil {
		log.Printf("signing in: %v", err)
		d.answer(j, a.name+" isn't installed on this Mac yet.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if d.signedIn(ctx, a) {
		d.answer(j, "Already signed in to "+a.name+", mate. 🐾")
		return
	}
	err := d.runSignIn(ctx, cancel, j, a)
	if ctx.Err() == context.Canceled {
		return // replaced by a newer one
	}
	if err == nil && !d.signedIn(ctx, a) {
		err = errors.New("still not signed in")
	}
	reply := "You're in. 🐾 " + a.name + " is ready to go."
	if a.cmd == "agy" {
		reply += " That's for groups and other people. Our own chat uses the login on the Mac itself."
	}
	if err != nil {
		log.Printf("signing in to %s: %v", a.name, err)
		reply = "Crikey, signing in to " + a.name + " didn't work. Text \"login " + a.cmd + "\" to have another go."
	}
	d.answer(&job{Msg: j.Msg, At: time.Now()}, reply)
}

var (
	escapes    = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|\x1b\]8;[^\x07\x1b]*(?:\x07|\x1b\\)`)
	signInLink = regexp.MustCompile(`https://[^\s\x00-\x1f]+`)
	deviceCode = regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4,6}\b`)
)

// signInText turns what a sign-in printed into a text, or "" if it isn't all there yet.
func signInText(a *agent, out string) string {
	out = escapes.ReplaceAllString(out, "")
	link := signInLink.FindString(out)
	if link == "" {
		return ""
	}
	if a.cmd == "codex" {
		code := deviceCode.FindString(out)
		if code == "" {
			return ""
		}
		return "Open this, sign in to ChatGPT and enter the code " + code + " within 15 minutes. I'll text you when it's done. 🐾\n\n" + link
	}
	if !strings.Contains(strings.ToLower(out), "paste") {
		return ""
	}
	return "Open this and sign in, then text me the code it gives you within 15 minutes. 🐾\n\n" + link
}

// loginCommand prepares a sign-in or status command. Call cleanup after it.
func (d *dingo) loginCommand(ctx context.Context, a *agent, args []string) (cmd *exec.Cmd, cleanup func(), err error) {
	work, err := os.MkdirTemp("", "dingo-login-")
	if err != nil {
		return nil, nil, err
	}
	cleanup = func() { os.RemoveAll(work) }
	if a.cmd == "agy" {
		if cmd, err = sandboxed(ctx, a, d.work.agentHome(a.cmd, false), work, work, args...); err != nil {
			cleanup()
			return nil, nil, err
		}
	} else {
		cmd = exec.CommandContext(ctx, a.cmd, args...)
		cmd.Dir = work
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd, cleanup, nil
}

func (d *dingo) runSignIn(ctx context.Context, cancel context.CancelFunc, j *job, a *agent) error {
	cmd, cleanup, err := d.loginCommand(ctx, a, a.login)
	if err != nil {
		return err
	}
	defer cleanup()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w
	l := &pending{agent: a, stdin: stdin, cancel: cancel}
	d.mu.Lock()
	if d.login != nil {
		d.login.cancel()
	}
	d.login = l
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		if d.login == l {
			d.login = nil
		}
		d.mu.Unlock()
	}()
	if err := cmd.Start(); err != nil {
		return err
	}
	read := make(chan bool)
	go func() {
		defer close(read)
		out, told, buf := "", false, make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if !told {
				out += string(buf[:n])
				if text := signInText(a, out); text != "" {
					told = true
					d.answer(j, text)
				}
			}
			if err != nil {
				return
			}
		}
	}()
	err = cmd.Wait()
	w.Close()
	<-read
	return err
}

func (d *dingo) signedIn(ctx context.Context, a *agent) bool {
	if a.cmd == "agy" && !exists(d.work.agentHome(a.cmd, false)) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd, cleanup, err := d.loginCommand(ctx, a, a.status)
	if err != nil {
		log.Printf("checking %s: %v", a.name, err)
		return false
	}
	defer cleanup()
	return cmd.Run() == nil
}

// agentHome is the folder an agent keeps its conversations under.
func (w *worker) agentHome(name string, full bool) string {
	switch {
	case name == "codex":
		return filepath.Join(w.home, ".codex")
	case full:
		return w.home
	}
	return filepath.Join(w.logins, name)
}

// projectsOf is where Claude Code keeps a chat's conversations.
func (w *worker) projectsOf(c *chat) string {
	if c.Full {
		return w.projects
	}
	return filepath.Join(w.agentHome("claude", false), "projects")
}
