package dingo

import (
	"log"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dingo/src/agents"
	"dingo/src/connect"
	"dingo/src/people"
	"dingo/src/util"
	"dingo/src/work"
)

// Anyone who may ask in a chat can sign in to agents of their own, by texting "login
// claude", there or directly. The sign-in itself is always in their direct chat. What they ask then runs on their account and not the owner's, in the
// same sandbox. Of the owner's accounts they only get the one that a group uses for its
// usual agent, and only in that group: for another agent, and in a direct chat, they need
// their own. The owner picks accounts per chat instead, see accounts.go.

// personalID is the id of someone's own account, the same for each agent.
func personalID(handle string) string { return work.Personal + util.Hash(handle)[:12] }

// personalAccount is someone's own account of an agent, or empty.
func (d *dingo) personalAccount(handle, agent string) string {
	if d.owners[handle] || d.full[handle] {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if slices.Contains(d.st.Own[handle], agent) {
		return personalID(handle)
	}
	return ""
}

// accountBy is the account that someone's requests in a chat use for an agent. ok is false
// if they may not use that agent there, see above.
func (d *dingo) accountBy(c *work.Chat, group bool, handle, agent string) (id string, personal, ok bool) {
	if d.owners[handle] || d.full[handle] {
		return d.accountFor(c, agent), false, true
	}
	if id := d.personalAccount(handle, agent); id != "" {
		return id, true, true
	}
	if group && agent == d.agentFor(c).Cmd {
		return d.accountFor(c, agent), false, true
	}
	return "", false, false
}

// agentBy is the agent for someone's new talks: the chat's, unless they only have accounts
// of their own with others. It is nil if they may not use any.
func (d *dingo) agentBy(c *work.Chat, group bool, handle string) *agents.Agent {
	usual := d.agentFor(c)
	if d.owners[handle] || d.full[handle] || d.personalAccount(handle, usual.Cmd) != "" {
		return usual
	}
	for _, cmd := range agentOrder {
		if d.personalAccount(handle, cmd) != "" {
			return agents.All[cmd]
		}
	}
	if group {
		return usual
	}
	return nil
}

// needsOwn is the answer to someone who has to sign in first, or empty. named is the agent
// they asked for, or nil.
func (d *dingo) needsOwn(c *work.Chat, group bool, handle string, named *agents.Agent) string {
	if named == nil {
		if d.agentBy(c, group, handle) != nil {
			return ""
		}
		return "To ask me things here, you need an account of your own. 🐾 Text \"login claude\", \"login codex\" or \"login agy\" to sign in to one."
	}
	if _, _, ok := d.accountBy(c, group, handle, named.Cmd); ok {
		return ""
	}
	if group {
		return "Here you can use " + d.agentFor(c).Name + ", or an account of your own. 🐾 For " + named.Name + ", text \"@" + d.cfg.Trigger + " login " + named.Cmd + "\" here, or \"login " + named.Cmd + "\" to me directly."
	}
	return "For " + named.Name + ", you need an account of your own. 🐾 Text \"login " + named.Cmd + "\" to sign in."
}

func (d *dingo) setPersonal(handle, agent string, own bool) {
	d.mu.Lock()
	all := maps.Clone(d.st.Own) // what is saved is never changed in place
	if all == nil {
		all = map[string][]string{}
	}
	all[handle] = slices.DeleteFunc(slices.Clone(all[handle]), func(a string) bool { return a == agent })
	if own {
		all[handle] = append(all[handle], agent)
	}
	if len(all[handle]) == 0 {
		delete(all, handle)
	}
	d.st.Own = all
	d.mu.Unlock()
	d.saveState()
}

// personalCommand recognizes what anyone may text about their own accounts: "login
// codex", "logout codex" and "accounts".
func personalCommand(text string) (verb string, a *agents.Agent) {
	f := strings.Fields(strings.ToLower(strings.Trim(text, " ,:.!?")))
	switch {
	case len(f) == 1 && f[0] == "accounts":
		return "accounts", nil
	case len(f) == 2 && (f[0] == "login" || f[0] == "logout") && agents.Named(f[1]) != nil:
		return f[0], agents.Named(f[1])
	}
	return "", nil
}

// asksSomewhere reports whether someone may ask in a group, though they aren't approved
// everywhere. They can only text Dingo directly about their own accounts.
func (d *dingo) asksSomewhere(handle string) bool {
	files, _ := filepath.Glob(filepath.Join(d.work.Chats, "*", "access.yaml"))
	return slices.ContainsFunc(files, func(f string) bool {
		return slices.Contains(d.access(filepath.Base(filepath.Dir(f))).People, handle)
	})
}

// personal does what someone asks about their own accounts.
func (d *dingo) personal(j *job, verb string, a *agents.Agent) {
	sender := people.HandleKey(j.Msg.Sender)
	switch verb {
	case "login":
		if j.Msg.Chat.Group {
			if j = d.toDirect(j, a); j == nil {
				return
			}
		}
		d.signIn(j, a, personalID(sender), "")
	case "logout":
		if d.personalAccount(sender, a.Cmd) == "" {
			d.answer(j, "You aren't signed in to your own "+a.Name+". 🐾")
			return
		}
		if err := d.dropPersonal(sender, a.Cmd); err != nil {
			log.Printf("signing someone out: %v", err)
			d.answer(j, "Crikey, I couldn't delete that login. My log says why.")
			return
		}
		d.answer(j, "Done. 🐾 I deleted your "+a.Name+" login. In groups you can still use the group's usual agent.")
	case "accounts":
		reply := ""
		for _, cmd := range agentOrder {
			id := d.personalAccount(sender, cmd)
			if id == "" {
				continue
			}
			reply += "- " + agents.All[cmd].Name
			if email := d.work.AccountEmail(cmd, id); email != "" {
				reply += " (" + email + ")"
			}
			if !d.work.HasAccount(cmd, id) {
				reply += ", signed out"
			}
			reply += "\n"
		}
		if reply == "" {
			d.answer(j, "You haven't signed in to any. 🐾 Text \"login claude\", \"login codex\" or \"login agy\" to use your own. Without one, you can only ask in groups, with the group's usual agent.")
			return
		}
		d.answer(j, "Your own accounts, which I use for what you ask:\n\n"+reply+"\nText \"logout\" and an agent to remove one.")
	}
}

// dropPersonal deletes someone's own login.
func (d *dingo) dropPersonal(handle, agent string) error {
	d.mu.Lock()
	if l := d.logins[handle]; l != nil && l.agent.Cmd == agent {
		l.cancel()
	}
	d.mu.Unlock()
	if err := d.work.DropAccount(agent, personalID(handle)); err != nil {
		return err
	}
	d.setPersonal(handle, agent, false)
	return nil
}

// dropAllPersonal is for someone who may not ask anymore.
func (d *dingo) dropAllPersonal(handle string) {
	d.mu.Lock()
	own := d.st.Own[handle]
	d.mu.Unlock()
	for _, agent := range own {
		if err := d.dropPersonal(handle, agent); err != nil {
			log.Printf("deleting the login of someone who was removed: %v", err)
		}
	}
}

// signedInPersonally is the reply to someone who just signed in.
func (d *dingo) signedInPersonally(j *job, a *agents.Agent) string {
	d.setPersonal(people.HandleKey(j.Msg.Sender), a.Cmd, true)
	return "You're in. 🐾 What you ask me uses your own " + a.Name + " account now. Text \"logout " + a.Cmd + "\" to delete the login."
}

// personalNotice is what someone should know before they sign in.
func (d *dingo) personalNotice() string {
	return "\n\nYour login will be stored on " + d.boss() + "'s Mac, and what you ask me counts towards your plan."
}

// toDirect moves a sign-in that someone asked for in a group to their direct chat, or
// returns nil. In the group others would see the link and code, and could use them by mistake.
func (d *dingo) toDirect(j *job, a *agents.Agent) *job {
	login := "\"login " + a.Cmd + "\""
	if d.chatWith == nil {
		d.answer(j, "Text me "+login+" directly, and I'll send you the link there. 🐾")
		return nil
	}
	to, err := d.chatWith(people.HandleKey(j.Msg.Sender))
	if err != nil {
		log.Printf("finding someone's direct chat: %v", err)
		d.answer(j, "I can't start a chat with you. Text me "+login+" directly, and I'll send you the link there. 🐾")
		return nil
	}
	d.answer(j, "I'll text you directly to sign in. 🐾 If nothing comes, text me "+login+" there.")
	return &job{At: time.Now(), Msg: connect.Message{ID: j.Msg.ID + " direct", Chat: to, Sender: j.Msg.Sender, Sent: j.Msg.Sent}}
}

// personalUsers lists who has an account of their own, for the owner.
func (d *dingo) personalUsers() string {
	d.mu.Lock()
	own := d.st.Own
	d.mu.Unlock()
	var lines []string
	for handle, cmds := range own {
		name := d.people.Called(handle)
		if name == "" {
			name = handle
		}
		var which []string
		for _, cmd := range agentOrder {
			if slices.Contains(cmds, cmd) {
				which = append(which, agents.All[cmd].Name)
			}
		}
		lines = append(lines, "- "+name+": "+strings.Join(which, ", "))
	}
	if len(lines) == 0 {
		return ""
	}
	slices.Sort(lines)
	return "**People who use their own**\n" + strings.Join(lines, "\n") + "\n\n"
}

// loginTime is how long a sign-in waits.
const loginTime = 15 * time.Minute
