package work

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"dingo/src/agents"
	"dingo/src/util"
)

// Besides this Mac's own login, each agent can have named accounts. Each is a folder
// in data/accounts/ that only Dingo uses. What follows is about Claude's; the others
// are in homed.go. Dingo signs in there and renews the login.
// Requests get no more than the part that works for a few hours: in the sandbox
// as a pass, see pass.go, and with full access through a pipe, so that the
// owner's settings, MCP servers and conversations stay as they are. Never put it
// in the environment: agents in a sandbox can read that of other programs.

// A request with full access can't get a new token while it runs, so it starts
// with one that lasts at least this long.
const fullMargin = 4 * time.Hour

var accountName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}$`)

// AccountName reports whether an account can be called this. Texts can't tell one named
// after an agent from the agent.
func AccountName(s string) bool {
	return accountName.MatchString(s) && s != "default" && s != "mac" && agents.Named(s) == nil
}

// Personal is how the ids of accounts start that other people signed in to. They are only
// for what those people ask, so they aren't among the owner's.
const Personal = "user-"

func IsPersonal(id string) bool { return strings.HasPrefix(id, Personal) }

// CanCall reports whether the owner can call an account this.
func CanCall(name string) bool { return AccountName(name) && !IsPersonal(name) }

// DropAccount deletes an account's login, and the copies that chats got.
func (w *Worker) DropAccount(agent, name string) error {
	if !AccountName(name) {
		return errors.New("not a name for an account")
	}
	w.passes.Lock()
	defer w.passes.Unlock()
	homes, err := filepath.Glob(filepath.Join(w.Logins, "chats", "*", agent+"-"+name)) // also have conversations, which stay
	if err != nil {
		return err
	}
	for _, home := range homes {
		for _, f := range append(agents.LoginFiles[agent], "copied-from") {
			if err := os.Remove(filepath.Join(home, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return os.RemoveAll(w.accountDir(agent, name))
}

// accountDir is an account's folder. Claude's were there first, so they have no folder of
// their own around them.
func (w *Worker) accountDir(agent, name string) string {
	if agent == "claude" {
		return filepath.Join(w.Accounts, name)
	}
	return filepath.Join(w.Accounts, agent, name)
}

// AccountOf is the account that the owner chose for this chat, "mac" for this Mac's
// login, or empty.
func (c *Chat) AccountOf(agent string) string {
	if agent == "claude" {
		return c.Account
	}
	return c.Accounts[agent]
}

func (c *Chat) SetAccount(agent, name string) {
	if agent == "claude" {
		c.Account = name
		return
	}
	all := maps.Clone(c.Accounts) // saved copies share it
	if all == nil {
		all = map[string]string{}
	}
	if all[agent] = name; name == "" {
		delete(all, agent)
	}
	c.Accounts = all
}

// AccountNames lists the owner's named accounts of an agent.
func (w *Worker) AccountNames(agent string) (names []string) {
	dirs, _ := filepath.Glob(w.accountDir(agent, "*"))
	for _, dir := range dirs {
		if name := filepath.Base(dir); CanCall(name) && hasLogin(agent, dir) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// HasAccount reports whether a named account is signed in, as far as its file says.
func (w *Worker) HasAccount(agent, name string) bool {
	if agent != "claude" {
		return AccountName(name) && hasLogin(agent, w.accountDir(agent, name))
	}
	_, _, err := w.readAccount(name)
	return err == nil
}

// AccountWorks reports whether a named Claude account has a login that works, and
// renews it if that is due.
func (w *Worker) AccountWorks(ctx context.Context, name string) bool {
	w.passes.Lock()
	defer w.passes.Unlock()
	_, err := w.accountLogin(ctx, name, passMargin)
	return err == nil
}

func (w *Worker) readAccount(name string) (l login, raw []byte, err error) {
	gone := agents.Error{Text: fmt.Sprintf("The Claude account %q isn't signed in", name)}
	if !AccountName(name) {
		return l, nil, gone
	}
	raw, err = os.ReadFile(passPath(w.accountDir("claude", name)))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil, gone
	} else if err != nil {
		return l, nil, err
	}
	if l, err = readLogin(raw); err != nil || l.token == "" || !l.renews { // Claude empties a login that was refused
		return l, nil, gone
	}
	return l, raw, nil
}

// accountLogin returns an account's login, which it first renews if it has less
// than margin left. Call it with w.passes held.
func (w *Worker) accountLogin(ctx context.Context, name string, margin time.Duration) (login, error) {
	old, raw, err := w.readAccount(name)
	if err != nil || time.Until(old.until) > margin {
		return old, err
	}
	// A login can only be renewed once, so "stop" may not interrupt this.
	err = w.renewAccount(context.WithoutCancel(ctx), name, raw)
	now, _, readErr := w.readAccount(name)
	if err == nil {
		err = readErr
	}
	if readErr == nil && now.token != old.token && time.Until(now.until) > passMargin {
		return now, nil
	}
	log.Printf("renewing the Claude account %s didn't work: %v", name, err)
	if time.Until(old.until) <= passMargin {
		return old, agents.Error{Text: fmt.Sprintf("The login of the Claude account %q has run out", name)}
	}
	return old, util.WriteFile(passPath(w.accountDir("claude", name)), raw)
}

// renewAccount has Claude renew an account's login. It only does so for one that
// has run out, so the file says that it has.
func (w *Worker) renewAccount(ctx context.Context, name string, raw []byte) error {
	var all map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&all); err != nil {
		return errors.New("its login isn't in a form I know")
	}
	all["claudeAiOauth"].(map[string]any)["expiresAt"] = 1
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if err := util.WriteFile(passPath(w.accountDir("claude", name)), b); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "dingo-login-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd, err := w.AccountCommand(ctx, agents.All["claude"], name, tmp, renewArgs...)
	if err != nil {
		return err
	}
	return cmd.Run()
}

// A program that answers like a locked Keychain. Claude then keeps its login in a file.
const noKeychain = `#!/bin/sh
echo "security: SecKeychainItemCreateFromContent (<default>): User interaction is not allowed." >&2
exit 36
`

// AccountCommand prepares a command that signs in to an agent's account or renews it. tmp
// is an empty folder for it. The login stays out of the Keychain.
func (w *Worker) AccountCommand(ctx context.Context, a *agents.Agent, name, tmp string, args ...string) (*exec.Cmd, error) {
	if !AccountName(name) {
		return nil, errors.New("not a name for an account")
	}
	cli, err := agents.Path(a)
	if err != nil {
		return nil, err
	}
	dir := w.accountDir(a.Cmd, name)
	if err := w.openAccount(a.Cmd, dir); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "security"), []byte(noKeychain), 0o700); err != nil {
		return nil, err
	}
	profile := `(version 1)(allow default)(deny process-exec (literal "/usr/bin/security"))`
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append([]string{"-p", profile, cli}, args...)...)
	cmd.Dir = tmp
	cmd.Env = []string{"PATH=" + tmp + ":/usr/bin:/bin", "HOME=" + tmp, "TMPDIR=" + tmp, "USER=" + os.Getenv("USER"), "LANG=en_US.UTF-8",
		"DISABLE_AUTOUPDATER=1", "AGY_CLI_DISABLE_AUTO_UPDATE=true"}
	switch a.Cmd {
	case "claude":
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+dir)
	case "codex":
		cmd.Env = append(cmd.Env, "CODEX_HOME="+dir)
	case "agy":
		cmd.Env = append(cmd.Env, "HOME="+dir) // the last one counts
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd, nil
}

// accountToken returns a token for a request with full access. How it is passed on
// isn't documented, so this checks that Claude takes it: if it didn't, the
// request would quietly run on this Mac's login.
func (w *Worker) accountToken(ctx context.Context, name string) (token, scopes string, err error) {
	w.passes.Lock()
	l, err := w.accountLogin(ctx, name, fullMargin)
	w.passes.Unlock()
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "auth", "status")
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = 5 * time.Second
	done, err := agents.PassToken(cmd, l.token, l.scopes)
	if err != nil {
		return "", "", err
	}
	defer done()
	out, err := cmd.Output()
	var status struct {
		Method string `json:"authMethod"`
	}
	if json.Unmarshal(out, &status) != nil || status.Method != "oauth_token" {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", fmt.Errorf("Claude Code doesn't take the login of the account %s (%q, %v)", name, status.Method, err)
	}
	return l.token, l.scopes, nil
}

// SwitchAccount has a session carry on with another account, or with this Mac's
// login if it is empty. In the sandbox each Claude account has its own home, and the
// conversation moves there. With the other agents, each account has a conversation of its
// own in the session, as they can't read each other's.
func (w *Worker) SwitchAccount(c *Chat, t *Talk, account string) error {
	if t.Agent != "claude" {
		ids := maps.Clone(t.IDs) // saved copies share it
		if ids == nil {
			ids = map[string]string{}
		}
		had := t.ID != "" || t.Moved
		if t.ID != "" {
			ids[t.Account] = t.ID
		}
		t.ID = ids[account]
		delete(ids, account)
		t.IDs, t.Account, t.Moved = ids, account, had
		t.Notes, t.Timers = "", ""
		return nil
	}
	from, to := w.projectsOf(c, t), ""
	t.Account, t.Moved = account, t.Moved || t.ID != ""
	if to = w.projectsOf(c, t); t.ID == "" || from == to {
		return nil
	}
	slug := ClaudeSlug(w.Root(c))
	return moveTalk(t.ID, filepath.Join(from, slug), filepath.Join(to, slug))
}

// moveTalk moves the files of a Claude conversation.
func moveTalk(id, old, next string) error {
	if err := os.MkdirAll(next, 0o700); err != nil {
		return err
	}
	for _, f := range []string{id + ".jsonl", id} {
		if err := os.Rename(filepath.Join(old, f), filepath.Join(next, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("moving the Claude conversation: %w", err)
		}
	}
	os.Remove(old) // only succeeds once empty
	return nil
}
