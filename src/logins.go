package dingo

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"dingo/src/agents"
	"dingo/src/people"
	"dingo/src/work"
)

// Everything runs on the owner's subscriptions, with the logins of this Mac.
// The sandbox can't use Claude's and Antigravity's where they are, so Dingo passes
// them on, see work/pass.go. The owner signs in by texting "login" and an agent.
// Each agent can have more accounts, see accounts.go, and people can use their own, see
// personal.go.

// pending is a sign-in that is waiting for someone.
type pending struct {
	agent  string // or empty for a tool, see tools.go
	code   bool   // takes what they text back
	stdin  io.WriteCloser
	cancel context.CancelFunc
}

// signInCode returns the sign-in of someone that their message is the code for, or nil. It
// only counts in a direct chat, where the link went.
func (d *dingo) signInCode(handle string, group bool, text string) *pending {
	if group || len(text) < 20 || strings.ContainsAny(text, " \n\t") {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if l := d.logins[handle]; l != nil && l.code {
		return l
	}
	return nil
}

// signIn signs in to an agent. account is the id of one other than this Mac's login, and name
// what to call it, or empty to go by its email.
func (d *dingo) signIn(j *job, a *agents.Agent, account, name string) {
	if _, err := agents.Path(a); err != nil {
		log.Printf("signing in: %v", err)
		d.answer(j, a.Name+" isn't installed on this Mac yet.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), loginTime)
	defer cancel()
	called, text := a.Name, "login "+a.Cmd
	if name != "" {
		called, text = a.Name+" as "+name, text+" "+name
	}
	if account == "" && d.signedIn(ctx, a, "") { // a named one may be replaced
		d.answer(j, "Already signed in to "+a.Name+", mate. 🐾")
		return
	}
	err := d.signInAgent(ctx, cancel, j, a, account, name)
	if ctx.Err() == context.Canceled {
		return // replaced by a newer one
	}
	if err == nil && !d.signedIn(ctx, a, account) {
		err = errors.New("still not signed in")
	}
	reply := "You're in. 🐾 " + a.Name + " is ready to go."
	if work.IsPersonal(account) && err == nil {
		reply = d.signedInPersonally(j, a)
	} else if account != "" && err == nil {
		name = d.signedInAs(a, account, name)
		reply = "You're in. 🐾 This " + a.Name + " account is called " + name + ". Text \"account " + a.Cmd + " " + name + "\" in a chat to use it there, or \"default account " + a.Cmd + " " + name + "\" for every chat."
	}
	if err != nil {
		log.Printf("signing in to %s: %v", called, err)
		reply = "Crikey, signing in to " + called + " didn't work. Text \"" + text + "\" to have another go."
	}
	d.answer(&job{Msg: j.Msg, At: time.Now()}, reply)
}

var (
	escapes    = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|\x1b\]8;[^\x07\x1b]*(?:\x07|\x1b\\)`)
	signInLink = regexp.MustCompile(`https://[^\s\x00-\x1f]+`)
	deviceCode = regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4,6}\b`)
)

// signInText turns what a sign-in printed into a text, or "" if it isn't all there yet.
func signInText(a *agents.Agent, out string) string {
	out = escapes.ReplaceAllString(out, "")
	link := signInLink.FindString(out)
	if link == "" {
		return ""
	}
	if a.Cmd == "codex" {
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
func (d *dingo) loginCommand(ctx context.Context, a *agents.Agent, account string, args []string) (cmd *exec.Cmd, cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "dingo-login-")
	if err != nil {
		return nil, nil, err
	}
	cleanup = func() { os.RemoveAll(dir) }
	if account != "" {
		if cmd, err = d.work.AccountCommand(ctx, a, account, dir, args...); err != nil {
			cleanup()
			return nil, nil, err
		}
		return cmd, cleanup, nil
	}
	cmd = exec.CommandContext(ctx, a.Cmd, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	return cmd, cleanup, nil
}

// signInAgent runs the sign-in of an agent.
func (d *dingo) signInAgent(ctx context.Context, cancel context.CancelFunc, j *job, a *agents.Agent, account, name string) error {
	cmd, cleanup, err := d.loginCommand(ctx, a, account, a.Login)
	if err != nil {
		return err
	}
	defer cleanup()
	return d.runSignIn(j, cmd, &pending{agent: a.Cmd, code: a.Cmd != "codex", cancel: cancel}, func(out string) string {
		text := signInText(a, out)
		if text == "" {
			return ""
		}
		if account != "" { // the browser may still be signed in to another one
			with := " with the account you want to add"
			if work.IsPersonal(account) {
				with = " with your own account"
			} else if name != "" {
				with = " with the account you want to call " + name
			}
			text = strings.Replace(text, "sign in,", "sign in"+with+",", 1)
			text = strings.Replace(text, "sign in to ChatGPT", "sign in to ChatGPT"+with, 1)
		}
		if work.IsPersonal(account) {
			text += d.personalNotice()
		}
		return text
	})
}

// runSignIn runs a command that signs in, as l. tell turns what it has printed so far into a
// text, or "" if it isn't all there yet.
func (d *dingo) runSignIn(j *job, cmd *exec.Cmd, l *pending, tell func(out string) string) error {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w
	l.stdin = stdin
	d.mu.Lock()
	who := people.HandleKey(j.Msg.Sender)
	if had := d.logins[who]; had != nil {
		had.cancel()
	}
	if d.logins == nil {
		d.logins = map[string]*pending{}
	}
	d.logins[who] = l
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		if d.logins[who] == l {
			delete(d.logins, who)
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
				if text := tell(out); text != "" {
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

func (d *dingo) signedIn(ctx context.Context, a *agents.Agent, account string) bool {
	if account != "" && a.Cmd == "claude" {
		return d.work.AccountWorks(ctx, account)
	} else if account != "" && !d.work.HasAccount(a.Cmd, account) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd, cleanup, err := d.loginCommand(ctx, a, account, a.Status)
	if err != nil {
		log.Printf("checking %s: %v", a.Name, err)
		return false
	}
	defer cleanup()
	return cmd.Run() == nil
}
