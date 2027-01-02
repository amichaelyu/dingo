package dingo

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"dingo/src/agents"
	"dingo/src/work"
)

// In a chat with full access, agents also use Cloudflare's wrangler and Claude's MCP servers,
// with the logins that those keep on this Mac. The owner signs in to them by text: "login
// wrangler", "login mcp figma", "login mcp all", or "login mcp" to see which need it. Agents in
// the sandbox never get any of these.
//
// Most MCP servers are connectors, which belong to a claude.ai account. They go by the Claude
// account of the chat that asks, and are signed in to on claude.ai itself.

// toolCommand recognizes the owner's texts about tools. name is the MCP server, if any.
func toolCommand(text string) (tool, name string) {
	f := strings.Fields(text)
	if len(f) < 2 || !strings.EqualFold(f[0], "login") {
		return "", ""
	}
	switch strings.ToLower(f[1]) {
	case "wrangler", "cloudflare":
		if len(f) == 2 {
			return "wrangler", ""
		}
	case "mcp":
		return "mcp", strings.Join(f[2:], " ")
	}
	return "", ""
}

func (d *dingo) signInTool(j *job, tool, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), loginTime)
	defer cancel()
	if tool == "wrangler" {
		d.signInWrangler(ctx, cancel, j)
		return
	}
	d.signInServer(ctx, cancel, j, name)
}

// signedInTool is the last answer to a sign-in that waited for the owner.
func (d *dingo) signedInTool(ctx context.Context, j *job, called, text string, err error) {
	if ctx.Err() == context.Canceled {
		return // replaced by a newer one
	}
	reply := "You're in. 🐾 I can use " + called + " from your next message on."
	if err != nil {
		log.Printf("signing in to %s: %v", called, err)
		reply = "Crikey, signing in to " + called + " didn't work. Text \"" + text + "\" to have another go."
	}
	d.answer(&job{Msg: j.Msg, At: time.Now()}, reply)
}

// wranglerCode comes after other links, such as in its banner.
var wranglerCode = regexp.MustCompile(`(?i)please visit:\s+(https://\S+)\s+and enter the code:\s+(\S+)\s`)

func wranglerText(out string) string {
	m := wranglerCode.FindStringSubmatch(escapes.ReplaceAllString(out, ""))
	if m == nil {
		return ""
	}
	return "Open this, sign in to Cloudflare and enter the code " + m[2] + " within 5 minutes. I'll text you when it's done. 🐾\n\n" + m[1]
}

func (d *dingo) signInWrangler(ctx context.Context, cancel context.CancelFunc, j *job) {
	cmd := exec.CommandContext(ctx, "bunx", "wrangler", "login", "--device", "--browser=false")
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "WRANGLER_HIDE_BANNER=true")
	cmd.WaitDelay = 5 * time.Second
	err := d.runSignIn(j, cmd, &pending{cancel: cancel}, wranglerText)
	d.signedInTool(ctx, j, "wrangler", "login wrangler", err)
}

// server is an MCP server of Claude's.
type server struct {
	name   string
	needs  bool // a sign-in
	remote bool // could have one at all
}

const connector = "claude.ai " // how the names of connectors start

// called is its name in texts. Those of plugins are like plugin:Notion:notion.
func (s server) called() string {
	name := strings.TrimPrefix(s.name, connector)
	if strings.HasPrefix(name, "plugin:") {
		name = name[strings.LastIndex(name, ":")+1:]
	}
	return name
}

var serverLine = regexp.MustCompile(`^(.+?): (.+) - (.+)$`)

// readServers reads what "claude mcp list" prints.
func readServers(out string) (all []server) {
	for line := range strings.Lines(escapes.ReplaceAllString(out, "")) {
		if m := serverLine.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			all = append(all, server{m[1], strings.Contains(m[3], "Needs authentication"), strings.HasPrefix(m[2], "https://") || strings.HasPrefix(m[2], "http://")})
		}
	}
	return all
}

// pickServers finds the servers that a name in a text is about. One that needs a sign-in
// comes before others called the same.
func pickServers(all []server, name string) []server {
	var found, need []server
	for _, s := range all {
		if s.remote && (strings.EqualFold(s.name, name) || strings.EqualFold(s.called(), name)) {
			found = append(found, s)
			if s.needs {
				need = append(need, s)
			}
		}
	}
	if len(need) > 0 {
		return need
	}
	return found
}

// claudeIn is the Claude account that a chat uses.
func (d *dingo) claudeIn(key string) string {
	d.mu.Lock()
	c := d.st.Chats[key]
	d.mu.Unlock()
	if c == nil {
		c = &work.Chat{}
	}
	return d.accountFor(c, "claude")
}

// servers lists the MCP servers that Claude has with an account: its connectors, and what is
// set up on this Mac.
func (d *dingo) servers(ctx context.Context, account string) ([]server, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	list := func(account string) ([]server, error) {
		cmd, cleanup, err := d.loginCommand(ctx, agents.All["claude"], account, []string{"mcp", "list"})
		if err != nil {
			return nil, err
		}
		defer cleanup()
		out, err := cmd.Output()
		return readServers(string(out)), err
	}
	here, err := list("")
	if account == "" || err != nil {
		return here, err
	}
	if !d.work.AccountWorks(ctx, account) { // also renews it
		return nil, errors.New("the Claude account isn't signed in")
	}
	theirs, err := list(account)
	here = slices.DeleteFunc(here, func(s server) bool { return strings.HasPrefix(s.name, connector) })
	return append(theirs, here...), err
}

func (d *dingo) signInServer(ctx context.Context, cancel context.CancelFunc, j *job, name string) {
	account := d.claudeIn(j.Msg.Chat.ID)
	all, err := d.servers(ctx, account)
	if err != nil {
		log.Printf("listing MCP servers: %v", err)
		d.answer(j, "Crikey, I couldn't look up Claude's MCP servers. My log says why.")
		return
	}
	var need []server
	for _, s := range all {
		if s.needs {
			need = append(need, s)
		}
	}
	if name == "" || strings.EqualFold(name, "all") {
		if len(need) == 0 {
			d.answer(j, "None of Claude's MCP servers needs a sign-in. 🐾")
			return
		}
		if name == "" {
			d.answer(j, "These need a sign-in:\n\n"+serverNames(need)+"\n\nText \"login mcp\" and a name, or \"login mcp all\" for all the links.")
			return
		}
		d.answer(j, d.allLinks(ctx, account, need))
		return
	}
	found := pickServers(all, name)
	switch {
	case len(found) == 0:
		reply := "Claude has no MCP server called " + name + " that takes a sign-in."
		if len(need) > 0 {
			reply += " These need one:\n\n" + serverNames(need)
		}
		d.answer(j, reply)
		return
	case len(found) > 1:
		var names []string
		for _, s := range found {
			names = append(names, "\"login mcp "+s.name+"\"")
		}
		d.answer(j, "There are several of those. Text me "+strings.Join(names, " or ")+".")
		return
	}
	s := found[0]
	if !s.needs {
		d.answer(j, "Already signed in to "+s.called()+", mate. 🐾")
		return
	}
	if strings.HasPrefix(s.name, connector) {
		link, err := d.connectorLink(ctx, account, s)
		if err != nil {
			log.Printf("signing in to %s: %v", s.name, err)
			d.answer(j, "Crikey, I couldn't get the link for "+s.called()+". My log says why.")
			return
		}
		d.answer(j, "Open this and sign in to "+s.called()+d.withClaude(account)+" I can use it from your next message after that. 🐾\n\n"+link)
		return
	}
	// It only takes the address back in a terminal, which script gives it.
	cmd := exec.CommandContext(ctx, "/usr/bin/script", "-q", "/dev/null", "claude", "mcp", "login", "--no-browser", s.name)
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = 5 * time.Second
	err = d.runSignIn(j, cmd, &pending{code: true, cancel: cancel}, func(out string) string { return serverText(s.called(), out) })
	d.signedInTool(ctx, j, s.called(), "login mcp "+s.called(), err)
}

// serverText turns what the sign-in to an MCP server printed into a text, or "".
func serverText(called, out string) string {
	out = escapes.ReplaceAllString(out, "")
	link := signInLink.FindString(out)
	if link == "" || !strings.Contains(out, "paste the redirect URL") {
		return ""
	}
	return "Open this and sign in to " + called + ". It ends on a page that doesn't load: copy the whole address of that page and text it to me within 15 minutes. 🐾\n\n" + link
}

// withClaude says which Claude account the browser has to be signed in to.
func (d *dingo) withClaude(account string) string {
	if email := d.work.AccountEmail("claude", account); email != "" {
		return ", in a browser where claude.ai is signed in as " + email + "."
	}
	return ", in a browser where claude.ai is signed in to " + d.accountTitle("claude", account) + "."
}

func serverNames(all []server) string {
	var lines []string
	for _, s := range all {
		lines = append(lines, "- "+s.called())
	}
	return strings.Join(lines, "\n")
}

// connectorLink gets the link that signs in to a connector. It has the account's organization
// in it, which Claude takes from the account's own folder.
func (d *dingo) connectorLink(ctx context.Context, account string, s server) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd, cleanup, err := d.loginCommand(ctx, agents.All["claude"], account, []string{"mcp", "login", "--no-browser", s.name})
	if err != nil {
		return "", err
	}
	defer cleanup()
	out, err := cmd.CombinedOutput()
	link := signInLink.FindString(escapes.ReplaceAllString(string(out), ""))
	if err == nil && link == "" {
		err = errors.New("it printed no link")
	}
	return link, err
}

// allLinks is the answer to "login mcp all".
func (d *dingo) allLinks(ctx context.Context, account string, need []server) string {
	links := make([]string, len(need))
	var wg sync.WaitGroup
	slots := make(chan bool, 4)
	for i, s := range need {
		if !strings.HasPrefix(s.name, connector) {
			continue
		}
		wg.Go(func() {
			slots <- true
			defer func() { <-slots }()
			var err error
			if links[i], err = d.connectorLink(ctx, account, s); err != nil {
				log.Printf("signing in to %s: %v", s.name, err)
			}
		})
	}
	wg.Wait()
	var ready, single, failed []string
	for i, s := range need {
		switch {
		case links[i] != "":
			ready = append(ready, s.called()+": "+links[i])
		case strings.HasPrefix(s.name, connector):
			failed = append(failed, s.called())
		default:
			single = append(single, "\"login mcp "+s.called()+"\"")
		}
	}
	var parts []string
	if len(ready) > 0 {
		parts = append(parts, "Open the ones you want"+d.withClaude(account)+" I can use each from your next message after you sign in. 🐾", strings.Join(ready, "\n\n"))
	}
	if len(single) > 0 {
		parts = append(parts, "These need an address back from you, so do them one at a time: "+strings.Join(single, ", ")+".")
	}
	if len(failed) > 0 {
		parts = append(parts, "I couldn't get a link for "+strings.Join(failed, ", ")+". My log says why.")
	}
	return strings.Join(parts, "\n\n")
}
