package work

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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

// login is what Claude keeps of a sign-in.
type login struct {
	pass   []byte // the login without the part that can renew it
	token  string
	until  time.Time // when it runs out
	scopes string    // what it is good for, separated by spaces
	renews bool
}

func readLogin(b []byte) (l login, err error) {
	var all struct {
		Login map[string]any `json:"claudeAiOauth"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&all) != nil || all.Login["accessToken"] == nil { // the error could quote it
		return l, errors.New("Claude's login isn't in a form I know")
	}
	if n, ok := all.Login["expiresAt"].(json.Number); ok {
		if ms, err := n.Int64(); err == nil {
			l.until = time.UnixMilli(ms)
		}
	}
	l.token, _ = all.Login["accessToken"].(string)
	if list, ok := all.Login["scopes"].([]any); ok {
		for _, s := range list {
			if s, ok := s.(string); ok {
				l.scopes = strings.TrimSpace(l.scopes + " " + s)
			}
		}
	}
	refresh, _ := all.Login["refreshToken"].(string)
	l.renews = refresh != ""
	delete(all.Login, "refreshToken")
	delete(all.Login, "refreshTokenExpiresAt")
	l.pass, err = json.Marshal(all)
	return l, err
}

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
	l, err := readLogin(out)
	return l.pass, l.until, err
}

// renewArgs is a request that is only there to have Claude renew its login.
var renewArgs = []string{"-p", "--model", "haiku", "--tools", "", "--strict-mcp-config", "--no-session-persistence", "Say ok."}

// renewLogin has Claude renew this Mac's login, which it does when it is used.
func renewLogin(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", renewArgs...)
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("renewing Claude's login: %w", err)
	}
	return nil
}

// givePass puts a fresh pass in home, if the one there is about to run out. It is
// for a named account, or this Mac's login.
func (w *Worker) givePass(ctx context.Context, home, account string) error {
	w.passes.Lock()
	defer w.passes.Unlock()
	if account != "" {
		l, err := w.accountLogin(ctx, account, passMargin)
		if err != nil {
			return err
		}
		if had, err := os.ReadFile(passPath(home)); err == nil && bytes.Equal(had, l.pass) {
			return nil
		}
		if err := os.MkdirAll(home, 0o700); err != nil {
			return err
		}
		return util.WriteFile(passPath(home), l.pass)
	}
	if time.Until(w.passUntil[home]) > passMargin && util.Exists(passPath(home)) {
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
	if w.passUntil == nil {
		w.passUntil = map[string]time.Time{}
	}
	w.passUntil[home] = until
	return nil
}

// AskHere runs one request on this Mac's logins, or a named account.
func (w *Worker) AskHere(ctx context.Context, dir, prompt, resume string, o agents.Options) (text, id string, err error) {
	if o.Agent.Cmd == "claude" && !o.Full {
		if err := w.givePass(ctx, o.Home, o.Account); err != nil {
			return "", "", err
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go w.keepPass(ctx, o.Home, o.Account)
	}
	if o.Agent.Cmd == "claude" && o.Full && o.Account != "" {
		if o.Token, o.Scopes, err = w.accountToken(ctx, o.Account); err != nil {
			return "", "", err
		}
	}
	if o.Agent.Cmd == "agy" && !o.Full {
		done, err := w.giveAgyLogin(ctx, o.Home, o.Account)
		if err != nil {
			return "", "", err
		}
		defer done()
	}
	if o.Agent.Cmd == "codex" && !o.Full {
		if o.Account != "" && !w.HasAccount("codex", o.Account) {
			return "", "", agents.Error{Text: fmt.Sprintf("The Codex account %q isn't signed in", o.Account)}
		}
		if err := w.openCodex(o.Home, o.Account); err != nil {
			return "", "", err
		}
		o.Env = []string{"CODEX_HOME=" + o.Home}
	} else if o.Agent.Cmd != "claude" && o.Account != "" {
		if o.Env, err = w.accountEnv(o.Agent, o.Account, o.Full); err != nil {
			return "", "", err
		}
	}
	return agents.Ask(ctx, dir, prompt, resume, o)
}

// keepPass renews the pass while a request runs. Claude picks up the new one.
func (w *Worker) keepPass(ctx context.Context, home, account string) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := w.givePass(ctx, home, account); err != nil && ctx.Err() == nil {
				log.Print(err)
			}
		}
	}
}

// agyLogin reads this Mac's Antigravity login: from its file, or the Keychain.
func (w *Worker) agyLogin(ctx context.Context) ([]byte, error) {
	if b, err := os.ReadFile(filepath.Join(w.Home, agents.AgyFolder, "antigravity-oauth-token-unified")); err == nil {
		return b, nil
	}
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", "gemini", "-a", "antigravity-unified", "-w").Output()
	if err != nil {
		return nil, agents.Error{Text: "Antigravity isn't signed in on this Mac"}
	}
	login := bytes.TrimSpace(out)
	if coded, ok := bytes.CutPrefix(login, []byte("go-keyring-base64:")); ok {
		if login, err = base64.StdEncoding.DecodeString(string(coded)); err != nil {
			return nil, errors.New("Antigravity's login in the Keychain isn't in a form I know") // the error could quote it
		}
	}
	if !json.Valid(login) {
		return nil, errors.New("Antigravity's login in the Keychain isn't in a form I know")
	}
	return login, nil
}

// giveAgyLogin hands an Antigravity login, this Mac's or a named account's, to the one that
// is about to start in home. It looks for it in a file there, and its own tools could read
// that too, whatever they are told: so the file is a pipe, which is gone once it has been
// read. The sandbox keeps it from writing the login down again. Call done afterwards.
func (w *Worker) giveAgyLogin(ctx context.Context, home, account string) (done func(), err error) {
	var login []byte
	if account != "" {
		login, err = w.agyAccountLogin(account)
	} else {
		login, err = w.agyLogin(ctx)
	}
	if err != nil {
		return nil, err
	}
	pipe := filepath.Join(home, agents.LoginFiles["agy"][0])
	clear := func() {
		for _, f := range append(agents.LoginFiles["agy"], "copied-from") { // also from older versions
			if err := os.Remove(filepath.Join(home, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				log.Printf("removing an Antigravity login: %v", err)
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(pipe), 0o700); err != nil {
		return nil, err
	}
	clear()
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	gone := make(chan bool)
	go func() {
		defer close(gone)
		defer clear()
		for ctx.Err() == nil {
			f, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0) // fails until it is being read
			if err == nil {
				os.Remove(pipe)
				f.Write(login)
				f.Close()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return func() { cancel(); <-gone }, nil
}
