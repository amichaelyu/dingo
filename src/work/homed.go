package work

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dingo/src/agents"
	"dingo/src/util"
)

// A named account of Codex or Antigravity is a home folder of its own, in
// data/accounts/<agent>/<name>/, with its login and its conversations. The agent renews
// the login there itself. Codex takes that folder as CODEX_HOME, also in the sandbox,
// where its commands can't read it. Antigravity only goes by HOME. With full access its
// commands get the real one back from zsh, and in the sandbox it gets a copy of the login,
// see giveAgyLogin.

// ownSettings are the owner's files that an account shares with this Mac's login. Links
// to them only matter with full access: the sandbox ignores or can't read them.
var ownSettings = map[string][]string{
	"codex": {".codex/config.toml", ".codex/AGENTS.md", ".codex/AGENTS.override.md", ".codex/hooks.json", ".codex/rules", ".codex/skills", ".codex/plugins"},
	"agy":   {".gemini/GEMINI.md", ".gemini/config", ".gemini/skills", agents.AgyFolder + "/settings.json"},
}

// agyShell is read by every zsh that Antigravity starts.
const agyShell = "export HOME=%s\nunset ZDOTDIR\n[ -r \"$HOME/.zshenv\" ] && . \"$HOME/.zshenv\"\ntrue\n"

// openAccount makes an account's folder and links the owner's settings into it.
func (w *Worker) openAccount(agent, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	settings := ownSettings[agent]
	if IsPersonal(filepath.Base(dir)) { // not the owner's
		settings = nil
	}
	for _, f := range settings {
		from, to := filepath.Join(w.Home, f), filepath.Join(dir, f)
		if agent == "codex" {
			to = filepath.Join(dir, filepath.Base(f))
		}
		if !util.Exists(from) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := os.Symlink(from, to); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	if agent != "agy" {
		return nil
	}
	shell := filepath.Join(dir, "shell")
	if err := os.MkdirAll(shell, 0o700); err != nil {
		return err
	}
	return util.WriteFile(filepath.Join(shell, ".zshenv"), fmt.Appendf(nil, agyShell, "'"+strings.ReplaceAll(w.Home, "'", `'\''`)+"'"))
}

// accountEnv has an agent use a named account.
func (w *Worker) accountEnv(a *agents.Agent, name string, full bool) ([]string, error) {
	if !w.HasAccount(a.Cmd, name) {
		return nil, agents.Error{Text: fmt.Sprintf("The %s account %q isn't signed in", a.Name, name)}
	}
	dir := w.accountDir(a.Cmd, name)
	if err := w.openAccount(a.Cmd, dir); err != nil {
		return nil, err
	}
	switch {
	case a.Cmd == "codex":
		return []string{"CODEX_HOME=" + dir}, nil
	case full:
		return []string{"HOME=" + dir, "ZDOTDIR=" + filepath.Join(dir, "shell"), "SHELL=/bin/zsh"}, nil
	}
	return nil, nil // it has a home in the sandbox already
}

// hasLogin reports whether an account's folder has a login in it.
func hasLogin(agent, dir string) bool {
	switch agent {
	case "claude":
		return util.Exists(passPath(dir))
	case "codex":
		return util.Exists(filepath.Join(dir, "auth.json"))
	}
	_, err := readAgyLogin(dir)
	return err == nil
}

// readAgyLogin reads the login in a home folder. It can be under two names, and a new
// sign-in may only write one.
func readAgyLogin(home string) (login []byte, err error) {
	var newest time.Time
	path := ""
	for _, name := range []string{"antigravity-oauth-token-unified", "antigravity-oauth-token"} {
		p := filepath.Join(home, agents.AgyFolder, name)
		if info, err := os.Stat(p); err == nil && info.Size() > 0 && info.ModTime().After(newest) {
			path, newest = p, info.ModTime()
		}
	}
	if path == "" {
		return nil, fs.ErrNotExist
	}
	return os.ReadFile(path)
}

func (w *Worker) agyAccountLogin(name string) ([]byte, error) {
	login, err := readAgyLogin(w.accountDir("agy", name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, agents.Error{Text: fmt.Sprintf("The Antigravity account %q isn't signed in", name)}
	}
	return login, err
}
