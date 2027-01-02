package work

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"dingo/src/util"
)

// HomeIn is the folder an agent keeps a chat's conversations under. In the sandbox each
// chat has one of its own: an agent can read all of it with its own tools, which are not
// held back like the commands it runs.
func (w *Worker) HomeIn(c *Chat, agent, account string) string {
	if c.Full {
		return w.AgentHome(agent, account, c.Full)
	}
	return filepath.Join(w.chatHomes(c), strings.TrimSuffix(agent+"-"+account, "-"))
}

// openCodex makes Codex's folder for a chat. Its login stays where it is, as it renews that
// itself, but the owner's instructions in that place are none of the chat's business.
func (w *Worker) openCodex(home, account string) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	login, link := filepath.Join(w.AgentHome("codex", account, false), "auth.json"), filepath.Join(home, "auth.json")
	if to, err := os.Readlink(link); err == nil && to == login {
		return nil
	}
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Symlink(login, link)
}

func (w *Worker) chatHomes(c *Chat) string { return filepath.Join(w.Logins, "chats", c.ID) }

// MoveIn moves Claude's conversations of a chat to its own home, from when all chats shared
// one.
func (w *Worker) MoveIn(c *Chat) error {
	if c.Full {
		return nil
	}
	slug := ClaudeSlug(w.Root(c))
	for _, t := range c.Talks {
		if t.Agent != "claude" || t.ID == "" {
			continue
		}
		old := filepath.Join(w.AgentHome("claude", t.Account, false), "projects", slug)
		if !util.Exists(filepath.Join(old, t.ID+".jsonl")) {
			continue
		}
		if err := moveTalk(t.ID, old, filepath.Join(w.projectsOf(c, t), slug)); err != nil {
			return err
		}
	}
	return nil
}

// AgentHome is the folder an agent keeps its conversations under, apart from HomeIn. account is the
// one of its accounts that it uses, if not this Mac's login.
func (w *Worker) AgentHome(name, account string, full bool) string {
	switch {
	case name != "claude" && account != "" && (name == "codex" || full):
		return w.accountDir(name, account)
	case name == "codex":
		return filepath.Join(w.Home, ".codex")
	case full:
		return w.Home
	case account != "":
		name += "-" + account
	}
	return filepath.Join(w.Logins, name)
}

// projectsOf is where Claude Code keeps a session of a chat.
func (w *Worker) projectsOf(c *Chat, t *Talk) string {
	if c.Full {
		return w.Projects
	}
	return filepath.Join(w.HomeIn(c, "claude", t.Account), "projects")
}
