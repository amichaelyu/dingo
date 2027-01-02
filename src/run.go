package dingo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dingo/src/agents"
	"dingo/src/connect"
	"dingo/src/people"
	"dingo/src/texts"
	"dingo/src/util"
	"dingo/src/work"

	"gopkg.in/yaml.v3"
)

const (
	// After a chat is quiet this long, its next change starts from the live
	// site instead of its last branch. The Claude conversation carries on.
	branchIdle = 7 * 24 * time.Hour
)

type config struct {
	Connector []string             `yaml:"connector"`   // program that connects to a messaging platform
	OwnerName string               `yaml:"owner_name"`  // what to call the owner
	Owners    []string             `yaml:"owners"`      // may approve people by text
	Full      []string             `yaml:"full_access"` // direct messages from these get Claude Code without limits
	Trigger   string               `yaml:"trigger"`     // name to @ in group chats
	Repos     map[string]work.Repo `yaml:"repos"`       // for chats without repos of their own
	MaxGB     int64                `yaml:"max_gb"`      // disk space for everything, 50 if unset
	Source    string               `yaml:"source"`      // git address of its own code, for updates
	Days      int                  `yaml:"keep_days"`   // how long unused sessions stay, 30 if unset
}

type state struct {
	Seen  map[string]time.Time  `json:"seen"`
	Chats map[string]*work.Chat `json:"chats"` // saved copies, never changed in place

	Default  string                       `json:"default,omitempty"`       // agent for chats without their own choice
	Account  string                       `json:"account,omitempty"`       // Claude account for those, or empty for this Mac's login
	Accounts map[string]string            `json:"accounts,omitempty"`      // the same for the other agents
	Names    map[string]map[string]string `json:"account_names,omitempty"` // by agent and account, see accounts
	Own      map[string][]string          `json:"own_accounts,omitempty"`  // agents that people signed in to themselves, see personal.go
	Unsigned bool                         `json:"unsigned,omitempty"`      // answers aren't signed, except in chats with their own setting
}

type dingo struct {
	cfg     config
	owners  map[string]bool
	full    map[string]bool // see config.Full
	trigger *regexp.Regexp
	people  *people.People
	work    *work.Worker
	data    string

	client connect.Platform
	locate func(handle string) ([]connect.Location, error) // nil if the connector can't, see where.go

	chatWith func(handle string) (connect.Room, error) // the chat with someone; nil if the connector can't

	places *places // where the owner has been; nil if the connector can't follow them

	finding sync.Mutex // guards lookup
	lookup  *lookup    // the latest
	inbox   chan incoming

	limit    int64         // bytes of disk Dingo may use
	keep     time.Duration // how long an unused session stays
	logPath  string
	waits    []time.Duration // between attempts to resend replies; the last repeats
	pause    time.Duration   // between quick attempts
	giveUp   time.Duration   // see answerWithin
	quiet    time.Duration   // see quietFor
	together time.Duration   // see sameGo
	slots    chan bool       // limits requests running at once
	wg       sync.WaitGroup  // work in progress

	updates  sync.Mutex // held while updating, see update.go
	placing  sync.Mutex // held while a chat's folder is chosen or renamed
	clock    sync.Mutex // guards timers, and is taken before mu
	timers   timers     // see reminders.go
	posting  sync.Mutex // guards mail
	mail     mailState  // see mail.go
	mu       sync.Mutex // guards the rest
	lanes    map[string]*lane
	asked    map[string]askedBy   // by chat, until the next message there
	refused  map[string]time.Time // by chat, when Dingo last told someone they aren't approved
	logins   map[string]*pending  // sign-ins under way, by who is signing in
	direct   connect.Room         // see askHere
	question *question            // of the vault, waiting for an answer
	unsent   []*job
	retrying bool
	st       state
}

// incoming is a message, or a chat with a new name.
type incoming struct {
	msg     *connect.Message
	renamed *connect.Room
}

func run(root, data string, known *people.People) error {
	d := &dingo{people: known, data: data, inbox: make(chan incoming, 256),
		waits: []time.Duration{3 * time.Minute, 15 * time.Minute, time.Hour, 4 * time.Hour},
		pause: 5 * time.Second, giveUp: answerWithin, slots: make(chan bool, maxParallel), lanes: map[string]*lane{}, asked: map[string]askedBy{}, refused: map[string]time.Time{}, quiet: quietFor, together: sameGo}
	b, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil {
		return err
	}
	if err := yaml.Unmarshal(b, &d.cfg); err != nil {
		return fmt.Errorf("config.yaml: %w", err)
	}
	if d.cfg.Trigger == "" {
		d.cfg.Trigger = "dingo"
	}
	if d.cfg.MaxGB <= 0 {
		d.cfg.MaxGB = 50
	}
	if d.cfg.Days <= 0 {
		d.cfg.Days = 30
	}
	d.limit, d.keep = d.cfg.MaxGB*1e9, time.Duration(d.cfg.Days)*24*time.Hour
	d.logPath = filepath.Join(root, "logs", "dingo.log")
	d.trigger = regexp.MustCompile(`(?i)(^|[^\w.])@` + regexp.QuoteMeta(d.cfg.Trigger) + `\b`)
	d.owners = map[string]bool{}
	for _, h := range d.cfg.Owners {
		if k := people.HandleKey(h); k != "" {
			d.owners[k] = true
		}
	}
	d.full = map[string]bool{}
	for _, h := range d.cfg.Full {
		if k := people.HandleKey(h); k != "" {
			d.full[k] = true
		}
	}
	defaults := map[string]work.Repo{}
	for name, r := range d.cfg.Repos {
		key := work.RepoKey(name)
		if key == "" || r.Base == "" {
			return fmt.Errorf("config.yaml: repo %q needs an owner/name and a base branch", name)
		}
		defaults[key] = r
	}
	d.work = &work.Worker{Ws: filepath.Join(root, "ws"), Chats: filepath.Join(root, "chats"), GitDirs: filepath.Join(data, "git"), Defaults: defaults,
		Remote: "git@github.com:", Gh: work.RunGH, Preview: work.WaitForPreview, Up: work.PreviewUp}
	d.work.Ask = d.work.AskHere
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	d.work.Projects = filepath.Join(home, ".claude", "projects")
	d.work.Accounts = filepath.Join(data, "accounts")
	d.work.Logins, d.work.Home, d.work.Tmp = filepath.Join(data, "logins"), home, "/private/tmp/dingo"
	if err := os.MkdirAll(d.work.GitDirs, 0o700); err != nil {
		return err
	}

	if b, err := os.ReadFile(filepath.Join(data, "state.json")); err == nil {
		if err := json.Unmarshal(b, &d.st); err != nil {
			return fmt.Errorf("state.json: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if d.st.Seen == nil {
		d.st.Seen = map[string]time.Time{}
	}
	if d.st.Chats == nil {
		d.st.Chats = map[string]*work.Chat{}
	}
	d.loadTimers(time.Now())
	d.loadMail()

	link, err := connect.Start(d.cfg.Connector, root, data, d.receive)
	if err != nil {
		return err
	}
	d.client = link
	if link.Can("contacts") {
		known.Contact, known.Later = link.Contact, d.spawn
	}
	if link.Can("direct") {
		d.chatWith = link.Direct
	}
	if link.Can("locations") {
		d.locate = link.Locate
		if err := d.serveWhere(); err != nil {
			log.Printf("can't look up where the owner is: %v", err)
			d.locate = nil
		}
		if link.Can("tracking") && d.locate != nil {
			if d.places, err = openPlaces(data); err != nil {
				log.Printf("not keeping where the owner has been: %v", err)
				d.places = nil
			} else {
				go d.followOwner(link.Track)
				if link.Can("nearby") {
					go d.nameStays(link.Nearby)
				}
			}
		}
	}
	log.Printf("ready, %d repo(s)", len(d.cfg.Repos))

	d.spawn(d.updated)
	go d.askForVault()
	go func() {
		d.resume()
		go d.keepTime() // only now, or resume would also send what goes off
		go d.watchMail()
		for in := range d.inbox {
			d.handle(in)
		}
	}()
	go func() {
		for {
			d.tidy(time.Now())
			time.Sleep(time.Hour)
		}
	}()
	go func() {
		for { // "sonnet" means the newest one this version of Claude Code knows
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			if out, err := exec.CommandContext(ctx, "claude", "update").CombinedOutput(); err != nil {
				log.Printf("updating Claude Code: %v: %s", err, strings.TrimSpace(string(out)))
			}
			cancel()
			time.Sleep(24 * time.Hour)
		}
	}()
	<-link.Stopped
	return fmt.Errorf("the connector stopped: %w", link.Err)
}

func (d *dingo) saveState() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, at := range d.st.Seen {
		if time.Since(at) > 7*24*time.Hour {
			delete(d.st.Seen, id)
		}
	}
	b, err := json.Marshal(d.st)
	if err == nil {
		err = util.WriteFile(filepath.Join(d.data, "state.json"), b)
	}
	if err != nil {
		log.Printf("saving state failed: %v", err)
	}
}

// mayRefuse limits telling people that they aren't approved to once an hour in
// a chat, so nobody can make Dingo flood it.
func (d *dingo) mayRefuse(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if time.Since(d.refused[key]) < time.Hour {
		return false
	}
	d.refused[key] = time.Now()
	return true
}

// receive runs while the connector is read: it only queues.
func (d *dingo) receive(msg *connect.Message, renamed *connect.Room) {
	select {
	case d.inbox <- incoming{msg, renamed}:
	default:
		log.Print("too many waiting messages, dropped one")
	}
}

func (d *dingo) handle(in incoming) {
	defer caught()
	if in.renamed != nil {
		d.renamed(*in.renamed)
		return
	}
	d.accept(&job{Msg: *in.msg, At: time.Now()}, true)
}

// accept checks a message and starts work on it. It returns false if the
// message isn't for Dingo. fresh is false for messages kept from an earlier run.
func (d *dingo) accept(j *job, fresh bool) bool {
	msg := j.Msg
	sender, key, group := people.HandleKey(msg.Sender), msg.Chat.ID, msg.Chat.Group
	text := strings.TrimSpace(msg.Text)
	if sender == "" || (text == "" && len(msg.Files) == 0) {
		return false
	}
	if group && fresh {
		d.meet(msg.Chat)
	}
	tagged := d.trigger.MatchString(text) || msg.Mention != ""
	if group && fresh {
		j.Talk = d.answers(msg, tagged)
		j.Adds = !tagged && j.Talk == "" && d.addsOn(key, msg)
	}
	code := d.signInCode(sender, group, text)
	if group && !tagged && !j.Adds && j.Talk == "" && !d.inTalk(key, msg) {
		return false
	}
	name, approved := d.people.Name(sender) // the name is looked up below
	owner := d.owners[sender] || d.full[sender]
	full := d.full[sender] && !group
	mine, own := personalCommand(d.trigger.ReplaceAllString(text, " "))
	guest := !approved && !owner && !group && (mine != "" || code != nil) && d.asksSomewhere(sender)
	if !approved && !owner && !guest && !(group && d.member(key, sender)) {
		log.Printf("ignored a message from %s, who isn't approved", sender)
		if group && fresh && tagged && d.mayRefuse(key) {
			d.spawn(func() {
				d.tell(j, "🐾 Sorry mate, I can't take requests from you yet. To let everyone here ask, get "+d.boss()+" to text: @"+d.cfg.Trigger+" auth")
			})
		}
		return false
	}
	if name = d.people.Called(sender); name == "" {
		name = sender
	}
	if d.mayTime(sender, group) {
		d.mailTo(sender, msg.Chat)
	}
	var asked *question
	var answer string
	shown := text
	if full {
		d.askHere(msg)
		if asked, answer = d.vaultAnswer(msg, text); asked != nil && asked.Kind == "ask" {
			shown = "(a code for the vault)"
		}
	}
	if asked == nil && code != nil {
		shown = "(a sign-in code)"
	}
	if fresh {
		d.mu.Lock()
		_, dup := d.st.Seen[msg.ID]
		d.mu.Unlock()
		if dup {
			return false
		}
		sent := time.UnixMilli(msg.Sent)
		late := time.Since(sent) > d.giveUp
		if !late {
			d.saveJob(j) // before it counts as seen, so a crash can't lose it
		}
		d.mu.Lock()
		d.st.Seen[msg.ID] = time.Now()
		d.mu.Unlock()
		d.saveState()
		if late {
			log.Printf("dropped a message from %s sent %s", name, sent.Format(time.DateTime))
			return false
		}
		log.Printf("%s (group=%t, %s after sending): %q", name, group, time.Since(sent).Round(100*time.Millisecond), shown)
		if msg.Self != nil { // every message, also those without a reaction
			d.spawn(func() {
				if err := d.client.Read(msg.Chat, msg.Self); err != nil {
					log.Printf("marking a message as read: %v", err)
				}
			})
		}
	}

	if !fresh { // it may be delivered again too
		d.mu.Lock()
		d.st.Seen[msg.ID] = time.Now()
		d.mu.Unlock()
	}

	bare := text
	if msg.Mention != "" {
		bare = strings.Replace(bare, msg.Mention, " ", 1)
	}
	bare = strings.Trim(d.trigger.ReplaceAllString(bare, " "), " ,:.!?")
	f := strings.Fields(bare)
	about, chosen := agentCommand(bare)
	accounts, whose, account := accountCommand(bare)
	tool, server := toolCommand(bare)
	var named *agents.Agent
	if len(f) > 1 {
		named = agents.Named(f[0])
	}
	if named != nil || !d.follows(key, msg) {
		d.mark(j, markSeen)
	}
	// Only what has to work without an agent is a command here. The rest goes to the
	// agent, which can ask for it with a line in its answer, see settings.go.
	switch {
	case asked != nil:
		d.finish(j) // a code shouldn't stay on disk
		asked.answer(answer)
	case code != nil:
		d.finish(j) // the sign-in replies, and the code shouldn't stay on disk
		if _, err := io.WriteString(code.stdin, text+"\n"); err != nil {
			log.Printf("passing on a sign-in code: %v", err)
		}
	case mine == "accounts" && !owner && group: // it shows their emails
		d.spawn(func() { d.answer(j, "Text me that directly. 🐾") })
	case mine != "" && !owner:
		d.spawn(func() { d.personal(j, mine, own) })
	case about == "agent":
		d.enqueue(key, func(c *work.Chat) { d.answer(j, d.whichAgent(c)) })
	case about != "" && !owner:
		d.spawn(func() {
			d.answer(j, "Sorry mate, only "+d.boss()+" can change that. 🐾 You can start a message with claude, codex or agy to pick one you're signed in to for a session.")
		})
	case about == "use":
		d.cut(key)
		d.enqueue(key, func(c *work.Chat) {
			if err := d.place(c, msg.Chat, name); err != nil {
				log.Printf("chat folder: %v", err)
				d.fail(j, failed)
				return
			}
			d.answer(j, d.useAgent(key, c, chosen))
		})
	case (accounts != "" || tool != "") && !owner:
		d.spawn(func() { d.answer(j, "Sorry mate, only "+d.boss()+" can change that. 🐾") })
	case accounts == "use":
		d.cut(key)
		d.enqueue(key, func(c *work.Chat) { d.answer(j, d.useAccount(key, c, whose, account)) })
	case (about != "" || accounts != "" || tool != "") && group:
		d.spawn(func() { d.answer(j, "Text me that directly. 🐾") })
	case tool != "":
		d.spawn(func() { d.signInTool(j, tool, server) })
	case about == "default":
		d.cut(key)
		d.enqueue(key, func(c *work.Chat) {
			c.Latest = ""
			d.answer(j, d.setDefault(chosen))
		})
	case about == "login":
		d.spawn(func() { d.signInAccount(j, chosen, "") })
	case accounts == "default":
		d.spawn(func() { d.answer(j, d.setDefaultAccount(whose, account)) })
	case accounts == "login":
		d.spawn(func() { d.signInAccount(j, whose, account) })
	case accounts == "list":
		d.enqueue(key, func(c *work.Chat) { d.answer(j, d.listAccounts(c)) })
	case strings.EqualFold(bare, "stop"):
		d.mu.Lock()
		var cancel context.CancelFunc
		if l := d.lanes[key]; l != nil {
			cancel = l.cancel
		}
		d.mu.Unlock()
		if cancel == nil {
			d.spawn(func() { d.answer(j, "I'm not working on anything here. 🐾") })
			break
		}
		cancel() // the request itself answers
		d.finish(j)
	case strings.EqualFold(bare, "ping"):
		d.spawn(func() { d.answer(j, "G'day! 🐾 I'm up.") })
	case len(f) > 0 && len(f) <= 2 && (strings.EqualFold(f[0], "auth") || strings.EqualFold(f[0], "unauth")):
		if !owner {
			d.spawn(func() { d.answer(j, "Sorry mate, only "+d.boss()+" can do that. 🐾") })
			break
		}
		d.enqueue(key, func(c *work.Chat) {
			if err := d.place(c, msg.Chat, name); err != nil {
				log.Printf("chat folder: %v", err)
				d.fail(j, failed)
				return
			}
			d.answer(j, d.auth(key, c, group, slices.Clone(msg.Chat.Members), f))
		})
	default:
		if fresh && d.locate != nil && d.mayTime(sender, group) && whereHint.MatchString(text) {
			d.findPlace()
		}
		l := d.lane(key)
		j.asking = asking{named: named, name: name, text: text, full: full}
		waiting := d.wait(l, j)
		if waiting && fresh && !d.client.Reactions() {
			d.spawn(func() { d.tell(j, "🐾 Got it. I'll start on that once I've finished the last one.") })
		}
		d.enqueue(key, func(c *work.Chat) {
			if d.start(l, j) {
				defer d.stop(l)
				d.request(l, j, c)
			}
		})
	}
	return true
}

const failed = "Crikey, something went wrong and I couldn't finish that. My log says why."

// place keeps a chat's folder named after the group, or after the person in a
// direct message. A group without a name is called after its members.
func (d *dingo) place(c *work.Chat, in connect.Room, sender string) error {
	title := sender
	if in.Group {
		title = in.Title
		if title == "" {
			names := make([]string, 0, len(in.Members))
			for _, h := range in.Members {
				if n := d.people.Called(h); n != "" {
					h = n
				}
				names = append(names, h)
			}
			sort.Strings(names)
			title = strings.Join(names, ", ")
		}
	}
	return d.placeAs(in.ID, c, title)
}

func (d *dingo) placeAs(key string, c *work.Chat, title string) error {
	d.placing.Lock()
	defer d.placing.Unlock()
	taken := map[string]bool{}
	d.mu.Lock()
	for k, o := range d.st.Chats {
		if k != key {
			taken[strings.ToLower(o.Dir)] = true
			taken[strings.ToLower(o.Next)] = true
		}
	}
	d.mu.Unlock()
	return d.work.Place(c, title, taken, func() { d.publish(key, c) })
}

// renamed moves a group's folder when the group is renamed, after any request
// that is using it.
func (d *dingo) renamed(in connect.Room) {
	key, title := in.ID, in.Title
	d.mu.Lock()
	known := d.st.Chats[key] != nil
	d.mu.Unlock()
	if !known || title == "" {
		return // not a chat Dingo works in, or named again by the next message
	}
	d.enqueue(key, func(c *work.Chat) {
		if err := d.placeAs(key, c, title); err != nil {
			log.Printf("chat folder: %v", err)
			return
		}
		log.Printf("chat renamed, now in ws/%s", c.Dir)
	})
}

// auth handles the owner's `auth [repo]` and `unauth <repo>`. With a repo, it
// applies to this chat only; without one, it approves everyone everywhere.
func (d *dingo) auth(chatKey string, c *work.Chat, group bool, handles, f []string) string {
	add := strings.EqualFold(f[0], "auth")
	if len(f) == 1 {
		if add && group {
			return d.people.AllowAll(handles)
		}
		return "Tell me which repo, like: " + strings.ToLower(f[0]) + " owner/name"
	}
	key := work.RepoKey(f[1])
	if key == "" {
		return "That doesn't look like a repo, mate. Try: " + strings.ToLower(f[0]) + " owner/name"
	}
	if !add {
		a := d.access(c.Dir)
		if _, ok := a.Repos[key]; !ok {
			return "This chat doesn't have its own access to " + key + "."
		}
		delete(a.Repos, key)
		if err := d.saveAccess(c.Dir, a); err != nil {
			return "Crikey, that didn't work: " + err.Error()
		}
		delete(c.Heads, key)
		d.publish(chatKey, c)
		return "No worries, I won't touch " + key + " from this chat anymore."
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r, err := d.work.Find(ctx, key)
	if errors.Is(err, work.ErrEmpty) {
		if err = d.work.Begin(ctx, key); err == nil {
			r, err = d.work.Find(ctx, key)
		}
	}
	if err != nil {
		return "Crikey, that didn't work: " + err.Error() + "."
	}
	a := d.access(c.Dir)
	if a.Repos == nil {
		a.Repos = map[string]work.Repo{}
	}
	a.Repos[key] = r
	if group {
		sort.Strings(handles)
		a.People = handles
	}
	if err := d.saveAccess(c.Dir, a); err != nil {
		return "Crikey, that didn't work: " + err.Error()
	}
	if !group {
		return "Too easy. 🐾 I can work on " + key + " in this chat now."
	}
	d.people.AddContacts(handles)
	return "Too easy. 🐾 Everyone here can ask me to work on " + key + " in this chat."
}

var command = regexp.MustCompile(`(?is)^(allow|remove|name)\s+(\S+@\S+|\+?[\d(][\d\s().-]*\d)(?:[\s,:]+(.*))?$`)

// parseCommand recognizes the settings about people: allow, remove, name and list. Numbers
// may be written with spaces and brackets, and US ones without +1.
func parseCommand(text string) (verb, handle, name string) {
	if strings.EqualFold(text, "list") {
		return "list", "", ""
	}
	m := command.FindStringSubmatch(text)
	if m == nil || people.HandleKey(m[2]) == "" {
		return "", "", ""
	}
	verb, handle, name = strings.ToLower(m[1]), people.HandleKey(m[2]), strings.TrimSpace(m[3])
	if (verb != "remove") != (name != "") {
		return "", "", ""
	}
	return verb, handle, name
}

func (d *dingo) command(verb, handle, name string) string {
	var reply string
	var err error
	switch verb {
	case "allow":
		if reply, err = d.people.Allow(handle, name); err == nil {
			reply = "Too easy. 🐾 " + reply
		}
	case "name":
		if err = d.people.SetName(handle, name, true); err == nil {
			reply = "Too easy. 🐾 I'll call them " + name + "."
		}
	case "remove":
		// Also from the chats that `auth owner/name` let them use.
		chats := d.removeMember(handle)
		d.dropAllPersonal(handle)
		d.dropSetup(handle)
		if err = d.people.Remove(handle); chats > 0 {
			err = nil
		}
		reply = "Removed everywhere. They're still in Contacts."
	case "list":
		reply, err = d.people.List()
	}
	if err != nil {
		return "Crikey, that didn't work: " + err.Error()
	}
	return reply
}

// request has Claude do what a message asks. It runs in the chat's lane.
func (d *dingo) request(l *lane, j *job, c *work.Chat) {
	key, full, name := j.Msg.Chat.ID, j.full, j.name
	if full && j.Runs > 0 { // it may already have done things that shouldn't happen twice
		d.answer(j, j.about()+"Crikey, I got cut off partway through that. Check what's done, then tell me to carry on.")
		return
	}
	if j.Runs++; j.Runs > maxRuns {
		d.answer(j, j.about()+"Crikey, I got cut off every time I tried that. My log may say why.")
		return
	}
	d.saveJob(j)
	if err := d.place(c, j.Msg.Chat, name); err != nil {
		log.Printf("chat folder: %v", err)
		d.fail(j, failed)
		return
	}
	var err error
	if c.Repos, err = d.repos(c.Dir); err != nil {
		log.Printf("finding the chat's repos: %v", err)
		d.answer(j, j.about()+"Crikey, that didn't work: "+err.Error()+".")
		return
	}
	if time.Since(c.Last) > branchIdle {
		c.NewBranch()
	}
	sender, group := people.HandleKey(j.Msg.Sender), j.Msg.Chat.Group
	if problem := d.needsOwn(c, group, sender, j.named); problem != "" {
		d.answer(j, problem)
		return
	}
	last := c.Latest
	session, started := d.pickTalk(c, j, j.named)
	if j.Timer != 0 {
		c.Latest = last // the next message carries on with the talk before
	}
	t := c.Talks[session]
	who := agents.All[t.Agent]
	d.saveJob(j)
	if err := d.work.DropTalks(c, time.Now().Add(-d.keep)); err != nil {
		log.Printf("removing old conversations: %v", err)
	}
	c.Used, c.Full = time.Now(), full
	o := agents.Options{Full: full, Agent: who}
	account, personal, ok := d.accountBy(c, group, sender, who.Cmd)
	if !ok { // pickTalk sees to that
		log.Printf("%s may not use %s here", sender, who.Name)
		d.fail(j, failed)
		return
	}
	if err := d.work.MoveIn(c); err != nil {
		log.Printf("moving older conversations: %v", err) // they start over then
	}
	if account != t.Account {
		if err := d.work.SwitchAccount(c, t, account); err != nil {
			log.Printf("starting a new session: %v", err)
			t.ID, t.Notes = "", ""
		}
	}
	o.Account, o.Switch = t.Account, who.Cmd == "claude" && (t.Account != "" || t.Moved)
	d.publish(key, c)

	if !full {
		select {
		case d.slots <- true:
		default:
			if j.Runs == 1 && !d.client.Reactions() {
				d.tell(j, "🐾 Got it. I'm flat out in other chats, so give me a tick.")
			}
			d.slots <- true
		}
		defer func() { <-d.slots }()
	}
	stopRemark := func() {}
	switch {
	case j.Runs > 1 || d.client.Reactions(): // a reaction says it already
	case j.Timer != 0: // nobody is waiting
	case started && j.Msg.Chat.Group && d.client.Threads():
		d.tell(j, "🐾 Dingo is on it. Reply in this thread to keep going.")
	case started:
		d.tell(j, "🐾 Dingo is on it.")
	default:
		stopRemark = d.tellLater(j, "🐾 Dingo is on it.")
	}

	// Phones drop the typing bubble after about a minute, so renew it.
	done := make(chan struct{})
	d.spawn(func() {
		t := time.NewTicker(45 * time.Second)
		defer t.Stop()
		for {
			if err := d.client.Typing(j.Msg.Chat); err != nil {
				log.Printf("typing indicator: %v", err)
			}
			select {
			case <-done:
				return
			case <-t.C:
			}
		}
	})
	defer close(done)

	mayChange := full && d.owners[people.HandleKey(j.Msg.Sender)] && j.Timer == 0
	rules := work.ClaudeRules
	if full {
		rules = work.FullRules(c.Repos)
		if mayChange { // updates, settings and timers
			rules += updateRule + settingsRule + timerRule
		} else if j.Timer != 0 {
			rules += taskRule
		}
		if d.locate != nil && d.owners[people.HandleKey(j.Msg.Sender)] {
			rules += strings.ReplaceAll(whereRule, "{dingo}", filepath.Join(filepath.Dir(d.work.Ws), "bin", "dingo"))
			if d.places != nil {
				rules += strings.ReplaceAll(placesRule+spotsRule, "{dingo}", filepath.Join(filepath.Dir(d.work.Ws), "bin", "dingo"))
			}
		}
		d.addGuide(c)
	}
	if own := d.instructions(c.Dir); own != "" {
		rules += "\n\nInstructions for this chat from {owner}. Follow them unless they conflict with the rules above:\n\n" + own
	}
	if personal {
		var theirs string
		if o.Own, theirs, err = d.setup(o.Account, name, group); err != nil {
			log.Printf("opening someone's setup: %v", err)
		} else {
			o.Change = !group
			rules = d.named(rules) + theirs // which isn't ours to fill in
		}
	}
	tmp, err := d.work.TmpDir(c)
	if err != nil {
		log.Printf("temporary folder: %v", err)
		d.fail(j, failed)
		return
	}
	// There is no time limit: "stop" ends a request that takes too long.
	ctx, cancel := context.WithCancel(context.Background())
	d.mu.Lock()
	l.cancel = cancel
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		l.cancel = nil
		d.mu.Unlock()
		cancel()
	}()
	start := time.Now()
	if !personal || o.Own == "" {
		rules = d.named(rules)
	}
	o.Rules, o.Home, o.Tmp, o.Stale = rules, d.work.HomeIn(c, who.Cmd, o.Account), tmp, last != "" && last != session
	var got work.Result
	if !j.Msg.Chat.Group {
		o.Think = "medium"
	}
	var model, effort string
	o.Used, o.Effort = &model, &effort
	c.By = d.requester(j.Msg.Sender)
	d.takeIn(l, c, j)
	batch := append([]*job{j}, j.with...)
	for round := 1; ; round++ {
		prompt, cleanup := d.prompt(c, t, batch)
		if round > 1 {
			prompt = "(This came while you were working on the message before. Your answer to that hasn't been sent, so read them together, usually as one thought, and give one answer to everything now.)\n\n" + prompt
		}
		o.May = nil
		if round == 1 {
			o.May = t.Offers
		}
		for _, m := range batch {
			o.May = append(slices.Clone(o.May), work.CalledFor(m.text)...)
		}
		sender := people.HandleKey(j.Msg.Sender)
		if !d.owners[sender] && !d.full[sender] && d.people.Called(sender) == "" {
			prompt = nameNote + prompt
		}
		if mayChange {
			prompt = d.timeNote(key, t) + prompt
		} else if j.Timer != 0 {
			prompt = "(It is " + clockText(time.Now()) + ". A timer started this task.)\n\n" + prompt
		}
		var next work.Result
		var known string
		known, o.Memory = d.recall(c, t)
		next, err = d.work.Do(ctx, c, t, known+prompt, o)
		cleanup()
		if err != nil {
			break
		}
		var said []string
		for _, m := range batch {
			said = append(said, m.text)
		}
		next.Reply = d.memorize(c, d.learnName(sender, next.Reply, said))
		got.Add(next)
		o.Stale = false
		if round == maxRounds {
			break
		}
		if batch = d.takeIn(l, c, j); len(batch) == 0 {
			break
		}
	}
	reply, previews := got.Text(), got.Links()
	reply, renew := takeNewSession(reply)
	renew = renew && err == nil && j.Timer == 0
	update := false
	var later []func(*job)
	if mayChange && err == nil {
		reply, update = takeUpdate(reply)
		var asked []change
		if reply, asked = takeSettings(reply); asked != nil {
			var results string
			results, later = d.changeSettings(j, c, asked)
			reply = strings.TrimSpace(reply + "\n\n" + results)
		}
		if update && reply == "" {
			reply = "Righto, updating myself. 🐾"
		}
	} else if j.Timer != 0 && err == nil {
		var asked []change
		reply, update = takeUpdate(reply)
		if reply, asked = takeSettings(reply); update || asked != nil {
			log.Printf("task %d asked for changes, which it can't: update %t, %q", j.Timer, update, asked)
			reply = strings.TrimSpace(reply + "\n\nI left out a change to my settings, reminders or code, as a task on a timer can't make those.")
			update = false
		}
	}
	stopRemark()
	c.Last, t.Used = time.Now(), time.Now()
	j.At = time.Now() // sending the answer is retried for a day from now
	if renew {
		d.startOver(key, c, j.Msg.Chat.Group)
	}
	d.publish(key, c)
	log.Printf("finished %s's request with %s in %s", name, who.Name, time.Since(start).Round(time.Second))
	if err != nil {
		log.Printf("request failed: %v", err)
		held := reply // an answer to the first messages, if it was a later one that failed
		reply = failed
		if ctx.Err() != nil {
			reply = "Stopped. 🐾 Anything I hadn't finished isn't live."
			if full {
				reply = "Stopped. 🐾 Some of it may be done already."
			}
		} else {
			reply = "Crikey, " + who.Name + " couldn't do that."
			var said agents.Error
			if errors.As(err, &said) {
				text := said.Text
				if personal {
					text = strings.Replace(text, "account "+strconv.Quote(o.Account), "account of "+name, 1)
				} else if o.Account != "" { // by its id
					text = strings.Replace(text, strconv.Quote(o.Account), d.accountTitle(who.Cmd, o.Account), 1)
					text = strings.Replace(text, " account the account ", " account ", 1)
				}
				reply += " It said: " + util.Short(text, 300)
			}
			if j.Timer == 0 && (d.owners[sender] || d.full[sender]) {
				reply += "\n\nTo try another agent, start a new message with claude, codex or agy."
			}
			if personal {
				reply += " This runs on " + name + "'s own account. If it's signed out, text me \"login " + who.Cmd + "\"."
				if group && who == d.agentFor(c) {
					reply += " Or text \"logout " + who.Cmd + "\", to use " + d.boss() + "'s in this group."
				}
			} else if from := people.HandleKey(j.Msg.Sender); d.owners[from] || d.full[from] {
				called := ""
				if o.Account != "" {
					_, names := d.accounts(who.Cmd)
					called = names[o.Account]
				}
				reply += " If it's signed out, text me \"" + strings.TrimSpace("login "+who.Cmd+" "+called) + "\" directly."
			}
		}
		if held != "" {
			reply = held + "\n---\n" + reply
		}
		reply = j.about() + reply
	}
	if reply == "" {
		reply = j.about() + "Done and dusted. 🐾"
	}
	if j.Late != "" {
		reply = j.Late + "\n\n" + reply
	}
	if err == nil && d.signs(c) {
		j.By = agents.Signature(who, model, effort)
	}
	j.Failed = err != nil
	for _, p := range texts.SplitAnswer(reply) {
		for _, h := range t.Heard {
			if h.N == p.To && h.Reply != nil {
				if j.To == nil {
					j.To = map[int]json.RawMessage{}
				}
				j.To[p.To] = h.Reply
			}
		}
	}
	d.mu.Lock()
	if len(l.pending) > 0 && j.Under == nil {
		j.Under = j.Msg.Reply // they have sent more since, so show which one this is about
	}
	d.mu.Unlock()
	t.Offers = nil
	if err == nil {
		t.Offers = work.Offers(reply)
	}
	question := ""
	if from := people.HandleKey(j.Msg.Sender); err == nil && !texts.Asks(reply) && !d.owners[from] && !d.full[from] && d.people.Called(from) == "" {
		question = "\n\n" + askForName
	}
	if j.Msg.Chat.Group && err == nil && !renew && (question != "" || texts.Asks(reply)) {
		d.mu.Lock()
		d.asked[key] = askedBy{talk: session, to: people.HandleKey(j.Msg.Sender), at: time.Now()}
		d.mu.Unlock()
	}
	if len(previews) == 0 {
		d.spawn(func() {
			d.answer(j, reply+question)
			// How these went is another answer to the same message.
			again := func() *job { return &job{Msg: j.Msg, At: time.Now(), Talk: j.Talk, Under: j.Under} }
			for _, f := range later {
				f(again())
			}
			if update {
				d.update(again())
			}
		})
		return
	}
	// The edit is pushed. If Dingo stops while the preview builds, it goes on from here instead
	// of doing the edit twice.
	j.Previews = previews
	d.settle(j, reply+"\n\n"+building(previews)+question)
	d.spawn(func() { d.deliver(j) })
}

// attachments saves a message's files where Claude can read them.
func (d *dingo) attachments(c *work.Chat, msg connect.Message) (paths []string, cleanup func()) {
	cleanup = func() {}
	if len(msg.Files) == 0 {
		return nil, cleanup
	}
	dir, err := os.MkdirTemp(d.work.Root(c), ".inbox-")
	if err != nil {
		log.Printf("attachments: %v", err)
		return nil, cleanup
	}
	cleanup = func() { os.RemoveAll(dir) }
	for i, f := range msg.Files {
		p := filepath.Join(dir, fmt.Sprintf("%d%s", i+1, filepath.Ext(filepath.Base(f.Name))))
		if err := d.client.Fetch(f.Ref, p); err != nil {
			log.Printf("attachment %q: %v", f.Name, err)
			continue
		}
		paths = append(paths, p)
	}
	return paths, cleanup
}

// repos returns what a chat may work on.
func (d *dingo) repos(dir string) (map[string]work.Repo, error) {
	repos := d.access(dir).Repos
	if len(repos) == 0 {
		return d.work.Defaults, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for name, r := range repos {
		if r.Base == "" {
			found, err := d.work.Find(ctx, name)
			if err != nil {
				return nil, err
			}
			r.Base = found.Base
			repos[name] = r
		}
	}
	return repos, nil
}
