package dingo

import (
	"slices"
	"strings"

	"dingo/src/agents"
	"dingo/src/work"
)

// The owner can sign in to more Claude accounts by text, and pick one for a chat
// or for every chat. Their logins are in data/accounts/, see work/accounts.go.
// Nothing switches by itself, not even at a usage limit.

const thisMac = "mac" // what texts call the login of this Mac

// accountCommand recognizes the owner's texts about Claude accounts: "account
// work" for this chat, "account default" to undo that, "default account work" for
// every chat, "login claude work", and "accounts".
func accountCommand(text string) (verb, name string) {
	f := strings.Fields(strings.ToLower(text))
	if len(f) == 3 && f[0] == "use" && f[1] == "account" {
		f = f[1:]
	}
	switch {
	case len(f) == 1 && (f[0] == "accounts" || f[0] == "account"):
		return "list", ""
	case len(f) == 2 && f[0] == "account":
		return "use", f[1]
	case len(f) == 3 && f[0] == "default" && f[1] == "account":
		return "default", f[2]
	case len(f) == 3 && f[0] == "login" && agents.Named(f[1]) == agents.All["claude"]:
		return "login", f[2]
	}
	return "", ""
}

// accountFor is the Claude account for a chat, or empty for this Mac's login.
func (d *dingo) accountFor(c *work.Chat) string {
	name := c.Account
	if name == "" {
		d.mu.Lock()
		defer d.mu.Unlock()
		name = d.st.Account
	}
	if name == thisMac {
		return ""
	}
	return name
}

// unknownAccount says so if there is no such account, or it is signed out.
func (d *dingo) unknownAccount(name string) string {
	if name == thisMac || d.work.HasAccount(name) {
		return ""
	}
	if !work.AccountName(name) {
		return "That can't be the name of an account. Use up to 20 letters, digits and dashes."
	}
	return "I'm not signed in to a Claude account called " + name + ". Text me \"login claude " + name + "\" directly."
}

func accountTitle(name string) string {
	if name == "" || name == thisMac {
		return "this Mac's own login"
	}
	return "the account " + name
}

// useAccount sets a chat's account. Its sessions carry on with it.
func (d *dingo) useAccount(key string, c *work.Chat, name string) string {
	if name == "default" {
		name = ""
	} else if problem := d.unknownAccount(name); problem != "" {
		return problem
	}
	c.Account = name
	d.publish(key, c)
	reply := "Too easy. 🐾 Claude uses " + accountTitle(d.accountFor(c)) + " in this chat now"
	if name == "" {
		reply += ", the default"
	}
	if a := d.agentFor(c); a.Cmd != "claude" {
		reply += ". But new sessions here use " + a.Name
	}
	return reply + "."
}

func (d *dingo) setDefaultAccount(name string) string {
	if problem := d.unknownAccount(name); problem != "" {
		return problem
	}
	if name == thisMac {
		name = ""
	}
	d.mu.Lock()
	d.st.Account = name
	d.mu.Unlock()
	d.saveState()
	return "Too easy. 🐾 Claude uses " + accountTitle(name) + " now, except in chats with their own setting."
}

func (d *dingo) listAccounts(c *work.Chat) string {
	d.mu.Lock()
	standard := d.st.Account
	d.mu.Unlock()
	here := d.accountFor(c)
	names := d.work.AccountNames()
	for _, name := range []string{standard, here} { // its folder may be gone
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "Claude only has this Mac's own login. 🐾 Text \"login claude work\" to add an account called work."
	}
	reply := "Claude accounts:\n"
	for _, name := range append([]string{""}, names...) {
		line := "\n- " + name
		if name == "" {
			line = "\n- " + thisMac + ", this Mac's own login"
		} else if !d.work.HasAccount(name) {
			line += ", signed out"
		}
		if name == standard {
			line += ", the default"
		}
		if name == here {
			line += ", used in this chat"
		}
		reply += line
	}
	return reply + "\n\nText \"account\" and a name to use one in a chat, or \"default account\" and a name for every chat."
}

// signInAccount signs in to a named Claude account.
func (d *dingo) signInAccount(j *job, name string) {
	claude := agents.All["claude"]
	switch {
	case name == thisMac:
		d.signIn(j, claude, "")
	case !work.AccountName(name):
		d.answer(j, d.unknownAccount(name))
	default:
		d.signIn(j, claude, name)
	}
}
