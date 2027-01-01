package work

import "path/filepath"

// AgentHome is the folder an agent keeps its conversations under. account is the
// Claude account it uses, if not this Mac's login.
func (w *Worker) AgentHome(name, account string, full bool) string {
	switch {
	case name == "codex":
		return filepath.Join(w.Home, ".codex")
	case full:
		return w.Home
	case name == "claude" && account != "":
		name += "-" + account
	}
	return filepath.Join(w.Logins, name)
}

// projectsOf is where Claude Code keeps a session of a chat.
func (w *Worker) projectsOf(c *Chat, t *Talk) string {
	if c.Full {
		return w.Projects
	}
	return filepath.Join(w.AgentHome("claude", t.Account, false), "projects")
}
