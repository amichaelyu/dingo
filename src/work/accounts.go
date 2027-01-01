package work

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"dingo/src/agents"
	"dingo/src/util"
)

// Besides this Mac's own login, Claude can have named accounts. Each is a folder
// in data/accounts/ that only Dingo uses: it signs in there and renews the login.
// Requests get no more than the part that works for a few hours: in the sandbox
// as a pass, see pass.go, and with full access through a pipe, so that the
// owner's settings, MCP servers and conversations stay as they are. Never put it
// in the environment: agents in a sandbox can read that of other programs.

// A request with full access can't get a new token while it runs, so it starts
// with one that lasts at least this long.
const fullMargin = 4 * time.Hour

var accountName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}$`)

// AccountName reports whether an account can be called this.
func AccountName(s string) bool { return accountName.MatchString(s) && s != "default" && s != "mac" }

func (w *Worker) accountDir(name string) string { return filepath.Join(w.Accounts, name) }

// AccountNames lists the named accounts.
func (w *Worker) AccountNames() (names []string) {
	files, _ := filepath.Glob(passPath(w.accountDir("*")))
	for _, f := range files {
		if name := filepath.Base(filepath.Dir(f)); AccountName(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// HasAccount reports whether a named account is signed in, as far as its file says.
func (w *Worker) HasAccount(name string) bool {
	_, _, err := w.readAccount(name)
	return err == nil
}

// AccountWorks reports whether a named account has a login that works, and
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
	raw, err = os.ReadFile(passPath(w.accountDir(name)))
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
	return old, util.WriteFile(passPath(w.accountDir(name)), raw)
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
	if err := util.WriteFile(passPath(w.accountDir(name)), b); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "dingo-login-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd, err := w.AccountCommand(ctx, name, tmp, renewArgs...)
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

// AccountCommand prepares a command that signs in to an account or renews it. tmp
// is an empty folder for it. The login stays out of the Keychain.
func (w *Worker) AccountCommand(ctx context.Context, name, tmp string, args ...string) (*exec.Cmd, error) {
	if !AccountName(name) {
		return nil, errors.New("not a name for an account")
	}
	cli, err := agents.Path(agents.All["claude"])
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(w.accountDir(name), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "security"), []byte(noKeychain), 0o700); err != nil {
		return nil, err
	}
	profile := `(version 1)(allow default)(deny process-exec (literal "/usr/bin/security"))`
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append([]string{"-p", profile, cli}, args...)...)
	cmd.Dir = tmp
	cmd.Env = []string{"PATH=" + tmp + ":/usr/bin:/bin", "HOME=" + tmp, "TMPDIR=" + tmp, "USER=" + os.Getenv("USER"), "LANG=en_US.UTF-8",
		"CLAUDE_CONFIG_DIR=" + w.accountDir(name), "DISABLE_AUTOUPDATER=1"}
	cmd.WaitDelay = 5 * time.Second
	return cmd, nil
}

// accountToken returns a token for a request with full access. How it is passed on
// isn't documented, so this checks that Claude takes it: if it didn't, the
// request would quietly run on this Mac's login.
func (w *Worker) accountToken(ctx context.Context, name string) (string, error) {
	w.passes.Lock()
	l, err := w.accountLogin(ctx, name, fullMargin)
	w.passes.Unlock()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "auth", "status")
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = 5 * time.Second
	done, err := agents.PassToken(cmd, l.token)
	if err != nil {
		return "", err
	}
	defer done()
	out, err := cmd.Output()
	var status struct {
		Method string `json:"authMethod"`
	}
	if json.Unmarshal(out, &status) != nil || status.Method != "oauth_token" {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("Claude Code doesn't take the login of the account %s (%q, %v)", name, status.Method, err)
	}
	return l.token, nil
}

// SwitchAccount has a session carry on with another account, or with this Mac's
// login if it is empty. In the sandbox each account has its own home, and the
// conversation moves there.
func (w *Worker) SwitchAccount(c *Chat, t *Talk, account string) error {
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
