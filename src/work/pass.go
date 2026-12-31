package work

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"dingo/src/agents"
	"dingo/src/util"
)

// Claude's login on this Mac is in the Keychain, which the sandbox can't open.
// Dingo reads it and leaves Claude a pass in its home folder there: the part
// that works for a few hours, without the part that can renew it. Commands
// that Claude runs can't read that folder.

const passMargin = 5 * time.Minute // Claude renews its login when this little is left

func passPath(home string) string { return filepath.Join(home, ".credentials.json") }

// macLogin returns the pass from this Mac's Claude login and when it runs out.
func macLogin(ctx context.Context) (pass []byte, until time.Time, err error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", "Claude Code-credentials", "-w").Output()
	if err != nil {
		return nil, until, fmt.Errorf("reading Claude's login from the Keychain: %w", err)
	}
	out = bytes.TrimSpace(out)
	if b, err := hex.DecodeString(string(out)); err == nil { // how it prints anything unusual
		out = b
	}
	var all struct {
		Login map[string]any `json:"claudeAiOauth"`
	}
	d := json.NewDecoder(bytes.NewReader(out))
	d.UseNumber()
	if d.Decode(&all) != nil || all.Login["accessToken"] == nil { // the error could quote it
		return nil, until, errors.New("Claude's login in the Keychain isn't in a form I know")
	}
	if n, ok := all.Login["expiresAt"].(json.Number); ok {
		if ms, err := n.Int64(); err == nil {
			until = time.UnixMilli(ms)
		}
	}
	delete(all.Login, "refreshToken")
	delete(all.Login, "refreshTokenExpiresAt")
	pass, err = json.Marshal(all)
	return pass, until, err
}

// renewLogin has Claude renew this Mac's login, which it does when it is used.
func renewLogin(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "-p", "--model", "haiku", "--tools", "", "--strict-mcp-config", "--no-session-persistence", "Say ok.")
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("renewing Claude's login: %w", err)
	}
	return nil
}

// givePass puts a fresh pass in home, if the one there is about to run out.
func (w *Worker) givePass(ctx context.Context, home string) error {
	w.passes.Lock()
	defer w.passes.Unlock()
	if time.Until(w.passUntil) > passMargin && util.Exists(passPath(home)) {
		return nil
	}
	pass, until, err := macLogin(ctx)
	if err == nil && time.Until(until) <= passMargin {
		if err = renewLogin(ctx); err == nil {
			pass, until, err = macLogin(ctx)
		}
	}
	if err != nil {
		return err
	}
	if time.Until(until) <= 0 {
		return agents.Error{Text: "Claude's login on this Mac has run out"}
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	if err := util.WriteFile(passPath(home), pass); err != nil {
		return err
	}
	w.passUntil = until
	return nil
}

// AskHere runs one request on this Mac's logins.
func (w *Worker) AskHere(ctx context.Context, dir, prompt, resume string, o agents.Options) (text, id string, err error) {
	if o.Agent.Cmd == "claude" && !o.Full {
		if err := w.givePass(ctx, o.Home); err != nil {
			return "", "", err
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go w.keepPass(ctx, o.Home)
	}
	if o.Agent.Cmd == "agy" && !o.Full {
		if err := w.giveAgyLogin(o.Home); err != nil {
			return "", "", err
		}
	}
	return agents.Ask(ctx, dir, prompt, resume, o)
}

// keepPass renews the pass while a request runs. Claude picks up the new one.
func (w *Worker) keepPass(ctx context.Context, home string) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := w.givePass(ctx, home); err != nil && ctx.Err() == nil {
				log.Print(err)
			}
		}
	}
}

// giveAgyLogin puts this Mac's Antigravity login in home, unless a newer one is
// there: without the Keychain it looks for it under another name.
func (w *Worker) giveAgyLogin(home string) error {
	from := filepath.Join(w.Home, agents.AgyFolder, "antigravity-oauth-token-unified")
	to := filepath.Join(home, agents.AgyFolder, "antigravity-oauth-token")
	ours, err := os.Stat(from)
	if err != nil {
		return agents.Error{Text: "Antigravity isn't signed in on this Mac"}
	}
	if theirs, err := os.Stat(to); err == nil && !theirs.ModTime().Before(ours.ModTime()) {
		return nil
	}
	login, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return util.WriteFile(to, login)
}
