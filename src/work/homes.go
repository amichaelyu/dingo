package work

import "path/filepath"

// AgentHome is the folder an agent keeps its conversations under.
func (w *Worker) AgentHome(name string, full bool) string {
	switch {
	case name == "codex":
		return filepath.Join(w.Home, ".codex")
	case full:
		return w.Home
	}
	return filepath.Join(w.Logins, name)
}

// projectsOf is where Claude Code keeps a chat's conversations.
func (w *Worker) projectsOf(c *Chat) string {
	if c.Full {
		return w.Projects
	}
	return filepath.Join(w.AgentHome("claude", false), "projects")
}
