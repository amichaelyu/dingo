package dingo

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"dingo/src/agents"
	"dingo/src/work"
)

// The owner can sign in to more accounts of an agent by text, and pick one for a chat
// or for every chat. Their logins are in data/accounts/, see work/accounts.go.
// Nothing switches by itself, not even at a usage limit.

const (
	thisMac = "mac" // what texts can always call the login of this Mac
	badName = "That can't be the name of an account. Use up to 20 letters, digits and dashes, and not the name of an agent."
)

// agentOrder is how lists name the agents.
var agentOrder = []string{"claude", "codex", "agy"}

// accountCommand recognizes the owner's texts about accounts: "account codex work" for
// this chat, "account codex default" to undo that, "default account codex work" for
// every chat, "login codex work", and "accounts". What they call an account is a name, see accounts. Without an agent, a is nil.
func accountCommand(text string) (verb string, a *agents.Agent, name string) {
	f := strings.Fields(strings.ToLower(text))
	if len(f) == 3 && f[0] == "login" {
		if a = agents.Named(f[1]); a != nil {
			return "login", a, f[2]
		}
		return "", nil, ""
	}
	if len(f) == 1 && f[0] == "accounts" {
		return "list", nil, ""
	}
	verb = "use"
	if len(f) > 2 && f[0] == "use" && f[1] == "account" {
		f = f[1:]
	} else if len(f) > 2 && f[0] == "default" && f[1] == "account" {
		verb, f = "default", f[1:]
	}
	if len(f) == 0 || f[0] != "account" {
		return "", nil, ""
	}
	if f = f[1:]; len(f) > 0 {
		if a = agents.Named(f[0]); a != nil {
			f = f[1:]
		}
	}
	switch {
	case len(f) == 1:
		return verb, a, f[0]
	case len(f) == 0 && verb == "use":
		return "list", nil, ""
	}
	return "", nil, ""
}

// accountFor is an agent's account for a chat, or empty for this Mac's login.
func (d *dingo) accountFor(c *work.Chat, agent string) string {
	name := c.AccountOf(agent)
	if name == "" {
		name = d.defaultAccount(agent)
	}
	if name == thisMac {
		return ""
	}
	return name
}

func (d *dingo) defaultAccount(agent string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if agent == "claude" {
		return d.st.Account
	}
	return d.st.Accounts[agent]
}

// accounts lists an agent's accounts, this Mac's login first, and what each is called. Only
// the name changes when the owner renames one: its folder, and what is saved about chats,
// go by an id, which is "mac" for this Mac's login.
func (d *dingo) accounts(agent string) (ids []string, names map[string]string) {
	d.mu.Lock()
	given := d.st.Names[agent]
	d.mu.Unlock()
	ids, names = d.work.AccountNames(agent), map[string]string{}
	for id := range given {
		if id != thisMac && !slices.Contains(ids, id) { // signed out
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	taken := map[string]bool{}
	for _, id := range ids {
		if names[id] = given[id]; names[id] == "" {
			names[id] = id
		}
		taken[names[id]] = true
	}
	mac := given[thisMac]
	if mac == "" {
		mac = nameFor(d.work.AccountEmail(agent, ""))
	}
	if mac == "" || taken[mac] {
		mac = thisMac
	}
	names[thisMac] = mac
	return append([]string{thisMac}, ids...), names
}

// nameFor is what an account is called until the owner says otherwise: the name in the
// domain of its email, such as example for mail.example.com.
func nameFor(email string) string {
	_, domain, _ := strings.Cut(strings.ToLower(email), "@")
	parts := strings.Split(domain, ".")
	if len(parts) < 2 {
		return ""
	}
	i := len(parts) - 2
	if i > 0 && slices.Contains([]string{"ac", "co", "com", "edu", "gov", "net", "org"}, parts[i]) { // ox.ac.uk
		i--
	}
	if !work.CanCall(parts[i]) {
		return ""
	}
	return parts[i]
}

// accountID finds an account by its name, or returns "". "mac" always works too.
func (d *dingo) accountID(agent, name string) string {
	if name == thisMac {
		return thisMac
	}
	ids, names := d.accounts(agent)
	for _, id := range ids {
		if names[id] == name {
			return id
		}
	}
	return ""
}

// free adds a number to a name if it is taken.
func free(name string, taken func(string) bool) string {
	name = name[:min(len(name), 17)] // leaves room for it
	for n, try := 2, name; ; n++ {
		if !taken(try) {
			return try
		}
		try = name + "-" + strconv.Itoa(n)
	}
}

// callAccount sets what an account is called.
func (d *dingo) callAccount(agent, id, name string) {
	d.mu.Lock()
	all, own := maps.Clone(d.st.Names), maps.Clone(d.st.Names[agent]) // what is saved is never changed in place
	if all == nil {
		all = map[string]map[string]string{}
	}
	if own == nil {
		own = map[string]string{}
	}
	own[id], all[agent] = name, own
	d.st.Names = all
	d.mu.Unlock()
	d.saveState()
}

// renameAccount recognizes "rename account codex work school". Only an agent asks for it.
func renameAccount(text string) (a *agents.Agent, from, to string) {
	f := strings.Fields(strings.ToLower(text))
	if len(f) != 5 || f[0] != "rename" || f[1] != "account" || agents.Named(f[2]) == nil {
		return nil, "", ""
	}
	return agents.Named(f[2]), f[3], f[4]
}

func (d *dingo) rename(a *agents.Agent, from, to string) string {
	id := d.accountID(a.Cmd, from)
	switch other := d.accountID(a.Cmd, to); {
	case id == "":
		return d.unknownAccount(a, from)
	case !work.CanCall(to) && (to != thisMac || id != thisMac):
		return badName
	case other != "" && other != id:
		return "There is another " + a.Name + " account called " + to + " already, so I changed nothing."
	}
	d.callAccount(a.Cmd, id, to)
	return "Too easy. 🐾 The " + a.Name + " account " + from + " is called " + to + " now."
}

// whose is the agent that an account without one is about: the one in use, unless only
// another one has an account called that.
func (d *dingo) whose(a, inUse *agents.Agent, name string) *agents.Agent {
	if a != nil {
		return a
	}
	has := func(agent string) bool { return d.accountID(agent, name) != "" }
	if name == "default" || has(inUse.Cmd) {
		return inUse
	}
	var found []*agents.Agent
	for _, cmd := range agentOrder {
		if has(cmd) {
			found = append(found, agents.All[cmd])
		}
	}
	if len(found) == 1 {
		return found[0]
	}
	return inUse
}

// unknownAccount says so if there is no such account, or it is signed out.
func (d *dingo) unknownAccount(a *agents.Agent, name string) string {
	if id := d.accountID(a.Cmd, name); id == thisMac || id != "" && d.work.HasAccount(a.Cmd, id) {
		return ""
	}
	if !work.CanCall(name) {
		return badName
	}
	return "I don't have a working " + a.Name + " account called " + name + ". Text me \"login " + a.Cmd + " " + name + "\" directly."
}

// accountTitle is what texts call the account with an id, or this Mac's login.
func (d *dingo) accountTitle(agent, id string) string {
	_, names := d.accounts(agent)
	switch name := names[id]; {
	case id != "" && id != thisMac && name == "": // its folder is gone
		return "the account " + id
	case id != "" && id != thisMac:
		return "the account " + name
	}
	if names[thisMac] == thisMac {
		return "this Mac's own login"
	}
	return "the account " + names[thisMac]
}

// useAccount sets a chat's account for an agent.
func (d *dingo) useAccount(key string, c *work.Chat, a *agents.Agent, name string) string {
	a = d.whose(a, d.agentFor(c), name)
	if name == "default" {
		name = ""
	} else if problem := d.unknownAccount(a, name); problem != "" {
		return problem
	} else {
		name = d.accountID(a.Cmd, name)
	}
	c.SetAccount(a.Cmd, name)
	d.publish(key, c)
	reply := "Too easy. 🐾 " + a.Name + " uses " + d.accountTitle(a.Cmd, d.accountFor(c, a.Cmd)) + " in this chat now"
	if name == "" {
		reply += ", the default"
	}
	if now := d.agentFor(c); now != a {
		reply += ". But new sessions here use " + now.Name
	}
	return reply + "."
}

func (d *dingo) setDefaultAccount(a *agents.Agent, name string) string {
	a = d.whose(a, d.agentFor(&work.Chat{}), name)
	if problem := d.unknownAccount(a, name); problem != "" {
		return problem
	}
	if name = d.accountID(a.Cmd, name); name == thisMac {
		name = ""
	}
	d.mu.Lock()
	if a.Cmd == "claude" {
		d.st.Account = name
	} else {
		all := maps.Clone(d.st.Accounts) // what is saved is never changed in place
		if all == nil {
			all = map[string]string{}
		}
		all[a.Cmd] = name
		d.st.Accounts = all
	}
	d.mu.Unlock()
	d.saveState()
	return "Too easy. 🐾 " + a.Name + " uses " + d.accountTitle(a.Cmd, name) + " now, except in chats with their own setting."
}

func (d *dingo) listAccounts(c *work.Chat) string {
	reply := ""
	for _, cmd := range agentOrder {
		standard, here := d.defaultAccount(cmd), d.accountFor(c, cmd)
		ids, names := d.accounts(cmd)
		for _, id := range []string{standard, here} { // its folder may be gone
			if id != "" && names[id] == "" {
				ids, names[id] = append(ids, id), id
			}
		}
		reply += "**" + agents.All[cmd].Name + "**\n"
		for _, id := range ids {
			line, known := "- "+names[id], id
			if id == thisMac {
				known = ""
			}
			if email := d.work.AccountEmail(cmd, known); email != "" {
				line += " (" + email + ")"
			}
			if id == thisMac {
				line += ", this Mac's own login"
			} else if !d.work.HasAccount(cmd, id) {
				line += ", signed out"
			}
			if known == standard {
				line += ", the default"
			}
			if known == here {
				line += ", used in this chat"
			}
			reply += line + "\n"
		}
		reply += "\n"
	}
	return reply + d.personalUsers() + "Text \"login codex\" to add one, \"account codex\" and a name to use it in a chat, or \"default account codex\" and a name for every chat. The same works with claude and agy."
}

// signInAccount signs in to an account. Without a name that is this Mac's login if it is
// signed out, and otherwise a new account, which then gets its name from its email.
func (d *dingo) signInAccount(j *job, a *agents.Agent, name string) {
	id := ""
	if name != "" {
		if id = d.accountID(a.Cmd, name); id == thisMac {
			d.signIn(j, a, "", "")
			return
		} else if id == "" && !work.CanCall(name) {
			d.answer(j, badName)
			return
		}
	} else if ctx, cancel := context.WithTimeout(context.Background(), time.Minute); !d.signedIn(ctx, a, "") {
		cancel()
		d.signIn(j, a, "", "")
		return
	} else {
		cancel()
	}
	if id == "" {
		want := name
		if want == "" {
			want = "account"
		}
		ids, _ := d.accounts(a.Cmd)
		id = free(want, func(s string) bool { return slices.Contains(ids, s) })
	}
	d.signIn(j, a, id, name)
}

// signedInAs names an account that was just signed in to, unless it has the name asked for.
func (d *dingo) signedInAs(a *agents.Agent, id, name string) string {
	_, names := d.accounts(a.Cmd)
	if name == "" {
		if name = nameFor(d.work.AccountEmail(a.Cmd, id)); name == "" {
			name = "account"
		}
		name = free(name, func(s string) bool {
			for other, taken := range names {
				if other != id && taken == s {
					return true
				}
			}
			return false
		})
	}
	if names[id] != name {
		d.callAccount(a.Cmd, id, name)
	}
	return name
}
