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
		if o.Token, err = w.accountToken(ctx, o.Account); err != nil {
			return "", "", err
		}
	}
	if o.Agent.Cmd == "agy" && !o.Full {
		if err := w.giveAgyLogin(ctx, o.Home, o.Account); err != nil {
			return "", "", err
		}
	}
	if o.Agent.Cmd != "claude" && o.Account != "" {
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

// giveAgyLogin puts an Antigravity login, this Mac's or a named account's, in home, where it looks for it
// under another name. It renews that copy itself, so it is only replaced after a
// new sign-in.
func (w *Worker) giveAgyLogin(ctx context.Context, home, account string) error {
	w.passes.Lock()
	defer w.passes.Unlock()
	var login []byte
	var err error
	if account != "" {
		login, err = w.agyAccountLogin(account)
	} else {
		login, err = w.agyLogin(ctx)
	}
	if err != nil {
		return err
	}
	to := filepath.Join(home, agents.AgyFolder, "antigravity-oauth-token")
	from := filepath.Join(home, "copied-from")
	last, _ := os.ReadFile(from)
	id, err := agyAccount(login)
	if err != nil {
		return err
	}
	if util.Exists(to) && string(last) == id {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if err := util.WriteFile(to, login); err != nil {
		return err
	}
	// Antigravity makes this one from the other and then prefers it, so an old one has to go.
	if err := os.Remove(to + "-unified"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return util.WriteFile(from, []byte(id))
}

// agyAccount tells sign-ins apart. The rest of a login changes as it is renewed.
func agyAccount(login []byte) (string, error) {
	var l struct {
		Token struct {
			Refresh string `json:"refresh_token"`
		} `json:"token"`
	}
	if json.Unmarshal(login, &l) != nil || l.Token.Refresh == "" {
		return "", errors.New("Antigravity's login isn't in a form I know")
	}
	return util.Hash(l.Token.Refresh), nil
}
