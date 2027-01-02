package dingo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dingo/src/agents"
	"dingo/src/connect"
	"dingo/src/people"
	"dingo/src/util"
	"dingo/src/work"
)

// These tests use no network, messaging platform or agent: those are fakes, and
// GitHub is a bare repo in a temp folder.

const (
	owner  = "+15550000001"
	robin  = "+15550000002"
	sam    = "+15550000003"
	site   = "club/site"
	secret = "club/secret"
)

type fakePlatform struct {
	mu        sync.Mutex
	sent      []string
	told      []string // remarks on the way to an answer
	thread    string   // that the last text went to
	failAfter int      // sends until one fails
	down      int      // sends that fail because nobody can be reached
	again     int      // sends that followed such a failure
	ids       int
	marks     []string       // reactions, after the message they are on
	at        map[string]int // where in sent each id is
	fixed     bool           // texts can't be edited
}

func (f *fakePlatform) Threads() bool { return true }

func (f *fakePlatform) Reactions() bool { return true }

func (f *fakePlatform) React(_ connect.Room, self json.RawMessage, emoji string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marks = append(f.marks, string(self)+emoji)
	return nil
}

func (f *fakePlatform) Send(o connect.Outgoing) (string, error) {
	text, reply, again := o.Text, o.Reply, o.Again
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.thread = string(reply); strings.HasPrefix(text, "🐾 ") {
		f.told = append(f.told, text)
		return f.id(), nil
	}
	if again {
		f.again++
	}
	if f.failAfter > 0 {
		if f.failAfter--; f.failAfter == 0 {
			f.down = 1
		}
	} else if f.down > 0 {
		f.down--
		return "", connect.ErrUnreachable
	}
	f.sent = append(f.sent, text)
	id := f.id()
	if f.at == nil {
		f.at = map[string]int{}
	}
	f.at[id] = len(f.sent) - 1
	return id, nil
}

func (f *fakePlatform) Edits() bool { return !f.fixed }

func (f *fakePlatform) Edit(id string, o connect.Outgoing) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent[f.at[id]] = o.Text
	return nil
}

func (f *fakePlatform) id() string {
	f.ids++
	return fmt.Sprint("sent-", f.ids)
}

func (f *fakePlatform) Typing(connect.Room) error { return nil }

func (f *fakePlatform) Read(connect.Room, json.RawMessage) error { return nil }

func (f *fakePlatform) Fetch(_ json.RawMessage, path string) error {
	return os.WriteFile(path, []byte("photo"), 0o600)
}

type call struct {
	dir, prompt, resume string
	agents.Options
}

type rig struct {
	*dingo
	t        *testing.T
	mu       sync.Mutex // guards calls; shadows dingo.mu
	out      *fakePlatform
	calls    []call
	contacts map[string]string
	edit     func(dir string) string // plays Claude: edits files, returns its answer
	n        int
}

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newRig(t *testing.T) *rig {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null",
		"GIT_AUTHOR_NAME": "Test", "GIT_AUTHOR_EMAIL": "test@example.com",
		"GIT_COMMITTER_NAME": "Test", "GIT_COMMITTER_EMAIL": "test@example.com",
	} {
		t.Setenv(k, v)
	}
	tmp := t.TempDir()
	for _, name := range []string{site, secret} {
		bare := filepath.Join(tmp, "hub", name+".git")
		if err := os.MkdirAll(bare, 0o755); err != nil {
			t.Fatal(err)
		}
		sh(t, bare, "git", "init", "-q", "--bare", "-b", "main")
		src := filepath.Join(tmp, "src", name)
		write(t, filepath.Join(src, "page.md"), "live\n")
		sh(t, src, "git", "init", "-q", "-b", "main")
		sh(t, src, "git", "add", "-A")
		sh(t, src, "git", "commit", "-q", "-m", "start")
		sh(t, src, "git", "push", "-q", bare, "main")
	}
	return newBareRig(t, tmp, map[string]work.Repo{site: {Base: "main", Preview: "https://{branch}.example.com"}})
}

// newBareRig is a rig for chats with these repos, which it doesn't create.
func newBareRig(t *testing.T, tmp string, repos map[string]work.Repo) *rig {
	t.Helper()
	r := &rig{t: t, out: &fakePlatform{}, contacts: map[string]string{}}
	data := filepath.Join(tmp, "data")
	for _, d := range []string{data, filepath.Join(tmp, "ws")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.dingo = &dingo{
		owners:  map[string]bool{owner: true},
		full:    map[string]bool{},
		trigger: regexp.MustCompile(`(?i)(^|[^\w.])@dingo\b`),
		data:    data,
		limit:   1 << 40,
		keep:    30 * 24 * time.Hour,
		logPath: filepath.Join(tmp, "dingo.log"),
		client:  r.out,
		st:      state{Seen: map[string]time.Time{}, Chats: map[string]*work.Chat{}, Own: map[string][]string{robin: agentOrder, sam: agentOrder}},
		waits:   []time.Duration{time.Millisecond},
		giveUp:  answerWithin,
		slots:   make(chan bool, maxParallel),
		lanes:   map[string]*lane{},
		asked:   map[string]askedBy{},
		refused: map[string]time.Time{},
		quiet:   time.Minute,
		people: &people.People{Path: filepath.Join(tmp, "allowed.yaml"), Contact: func(name, handle string) (bool, error) {
			_, had := r.contacts[handle]
			r.contacts[handle] = name
			return !had, nil
		}},
		work: &work.Worker{
			Ws: filepath.Join(tmp, "ws"), Chats: filepath.Join(tmp, "chats"), GitDirs: filepath.Join(data, "git"),
			Projects: filepath.Join(data, "logins", "claude", "projects"),
			Logins:   filepath.Join(data, "logins"), Home: filepath.Join(tmp, "home"), Tmp: filepath.Join(tmp, "tmp"),
			Remote:   filepath.Join(tmp, "hub") + "/",
			Defaults: repos,
			Preview:  func(context.Context, string) bool { return true },
		},
	}
	r.work.Ask = func(_ context.Context, dir, prompt, resume string, o agents.Options) (string, string, error) {
		r.mu.Lock()
		r.calls = append(r.calls, call{dir, prompt, resume, o})
		r.mu.Unlock()
		answer := "Hi."
		if r.edit != nil {
			answer = r.edit(dir)
		}
		return answer, "conv-1", nil
	}
	r.people.Later = r.spawn
	t.Cleanup(func() { r.wg.Wait() }) // or it still writes while its folder is removed
	if _, err := r.people.Allow(owner, "Alex"); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) msg(from, text string) connect.Message {
	r.n++
	id := time.Now().Format(time.RFC3339Nano) + string(rune('a'+r.n))
	return connect.Message{ID: id, Thread: id, Chat: connect.Room{ID: from, Members: []string{from}}, Sender: from, Text: text, Reply: json.RawMessage(`"` + id + `"`), Self: json.RawMessage(strconv.Quote(id)), Sent: time.Now().UnixMilli()}
}

func (r *rig) dm(from, text string) string { return r.deliver(r.msg(from, text)) }

func (r *rig) groupMsg(id, name, from, text string) connect.Message {
	m := r.msg(from, text)
	m.Chat = connect.Room{ID: id, Title: name, Group: true, Members: []string{owner, robin, sam}}
	return m
}

func (r *rig) group(guid, name, from, text string) string {
	return r.deliver(r.groupMsg(guid, name, from, text))
}

// inThread makes a message a reply in the thread that hangs from another.
func inThread(root, m connect.Message) connect.Message {
	m.Thread, m.InThread, m.Reply = root.ID, true, root.Reply
	return m
}

func (r *rig) handleMsg(m connect.Message) { r.handle(incoming{msg: &m}) }

// deliver handles a message and returns what Dingo sent back.
func (r *rig) deliver(m connect.Message) string {
	return r.after(incoming{msg: &m})
}

func (r *rig) rename(id, title string) string {
	return r.after(incoming{renamed: &connect.Room{ID: id, Title: title}})
}

func (r *rig) after(in incoming) string {
	before := len(r.sent())
	r.handle(in)
	r.wg.Wait()
	return strings.Join(r.sent()[before:], "\n")
}

func (r *rig) sent() []string {
	r.out.mu.Lock()
	defer r.out.mu.Unlock()
	return append([]string(nil), r.out.sent...)
}

// jobs counts the messages still waiting for an answer.
func (r *rig) jobs() int {
	files, _ := filepath.Glob(filepath.Join(r.data, "jobs", "*.json"))
	return len(files)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never happened: " + what)
		}
	}
}

func (r *rig) hub(name string, args ...string) string {
	return sh(r.t, r.work.Remote+name+".git", append([]string{"git"}, args...)...)
}

func (r *rig) branches(name string) []string {
	bs := strings.Fields(r.hub(name, "for-each-ref", "--format=%(refname:short)", "refs/heads"))
	slices.SortStableFunc(bs, func(a, b string) int { // main last
		if a == "main" && b != "main" {
			return 1
		} else if b == "main" && a != "main" {
			return -1
		}
		return 0
	})
	return bs
}

func has(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("got %q, want it to contain %q", got, want)
	}
}

func TestGroupsNeedAnAt(t *testing.T) {
	r := newRig(t)
	for _, text := range []string{"dingo ping", "mail dingo@example.com", "x.@dingo ping", "hello"} {
		if got := r.group("G", "Web", owner, text); got != "" {
			t.Errorf("%q was answered with %q", text, got)
		}
	}
	has(t, r.group("G", "Web", owner, "@Dingo ping"), "G'day")
	has(t, r.dm(owner, "ping"), "G'day")
}

func TestTagUnderAnotherName(t *testing.T) {
	r := newRig(t)
	m := r.groupMsg("G", "Web", owner, "@Good Boy ping")
	m.Mention = "@Good Boy"
	has(t, r.deliver(m), "G'day")
	m = r.groupMsg("G", "Web", owner, "@Robin ping")
	if got := r.deliver(m); got != "" {
		t.Fatalf("answered a tag for someone else: %q", got)
	}
}

func TestIgnoresStrangersRepeatsAndOldMessages(t *testing.T) {
	r := newRig(t)
	if got := r.dm(robin, "ping"); got != "" {
		t.Fatalf("answered a stranger: %q", got)
	}
	m := r.msg(owner, "ping")
	has(t, r.deliver(m), "G'day")
	if got := r.deliver(m); got != "" {
		t.Fatalf("answered the same message twice: %q", got)
	}
	m = r.msg(owner, "ping")
	m.Sent = time.Now().Add(-answerWithin - time.Hour).UnixMilli()
	if got := r.deliver(m); got != "" {
		t.Fatalf("answered an old message: %q", got)
	}
}

func TestAllowAddsToContacts(t *testing.T) {
	r := newRig(t)
	has(t, r.command(parseCommand("ALLOW "+robin+" Robin F")), "Robin F is approved")
	r.wg.Wait()
	if r.contacts[robin] != "Robin F" {
		t.Fatalf("contacts: %v", r.contacts)
	}
	has(t, r.dm(robin, "ping"), "G'day")
	// Someone approved can't approve others; it goes to Claude as a request.
	r.dm(robin, "allow "+sam+" Sam")
	if _, ok := r.people.Name(sam); ok {
		t.Fatal("a non-owner approved someone")
	}
	has(t, r.command(parseCommand("remove "+robin)), "Removed")
	if got := r.dm(robin, "ping"); got != "" {
		t.Fatalf("answered after removal: %q", got)
	}
}

func TestAuthEveryone(t *testing.T) {
	r := newRig(t)
	r.command(parseCommand("allow " + robin + " Robin"))
	has(t, r.group("G", "Web", robin, "@dingo auth"), "only Alex")
	if _, ok := r.people.Name(sam); ok {
		t.Fatal("a non-owner used auth")
	}
	has(t, r.group("G", "Web", owner, "@dingo AUTH"), "Everyone here")
	if len(r.contacts) != 3 || r.contacts[robin] != "Robin" {
		t.Fatalf("contacts: %v", r.contacts)
	}
	has(t, r.dm(sam, "ping"), "G'day")
}

func TestAuthRepoStaysInItsChat(t *testing.T) {
	r := newRig(t)
	has(t, r.group("G", "Secret", owner, "@dingo auth Club/Secret"), secret)
	r.group("G", "Secret", sam, "@dingo hello")
	if len(r.calls) != 1 {
		t.Fatalf("%d requests ran, want 1", len(r.calls))
	}
	dir := r.calls[0].dir
	if !util.Exists(filepath.Join(dir, secret, "page.md")) || util.Exists(filepath.Join(dir, site)) {
		t.Fatal("the chat should have the secret repo and nothing else")
	}
	if got := r.dm(sam, "ping") + r.group("H", "Other", sam, "@dingo ping"); got != "" {
		t.Fatalf("access leaked to another chat: %q", got)
	}
	has(t, r.group("G", "Secret", owner, "@dingo unauth club/secret"), "won't touch")
	if got := r.group("G", "Secret", sam, "@dingo ping"); got != "" {
		t.Fatalf("still has access after unauth: %q", got)
	}
	r.group("G", "Secret", owner, "@dingo hello")
	if util.Exists(filepath.Join(dir, secret)) {
		t.Fatal("the repo's files are still there after unauth")
	}
}

func TestAuthUnknownRepo(t *testing.T) {
	r := newRig(t)
	has(t, r.group("G", "Web", owner, "@dingo auth club/missing"), "can't reach")
	has(t, r.group("G", "Web", owner, "@dingo auth ../../etc"), "doesn't look like a repo")
}

func TestEditIsPushedToABranch(t *testing.T) {
	r := newRig(t)
	r.edit = func(dir string) string {
		write(t, filepath.Join(dir, site, "page.md"), "one\n")
		return "Fetched it!\nCOMMIT: Change the page"
	}
	got := r.dm(owner, "change it")
	has(t, got, "https://")
	if strings.Contains(got, "COMMIT") {
		t.Fatalf("commit line was sent: %q", got)
	}
	bs := r.branches(site)
	if len(bs) != 2 || bs[1] != "main" {
		t.Fatalf("branches: %v", bs)
	}
	if r.hub(site, "show", "main:page.md") != "live" || r.hub(site, "show", bs[0]+":page.md") != "one" {
		t.Fatal("the edit should be on the branch and not on main")
	}
	if s := r.hub(site, "log", "-1", "--format=%B", bs[0]); s != "Change the page" {
		t.Fatalf("commit message: %q", s)
	}
}

func TestFollowUpsBuildOnTheLastBranch(t *testing.T) {
	r := newRig(t)
	r.edit = func(dir string) string {
		p := filepath.Join(dir, site, "page.md")
		write(t, p, read(t, p)+"more\n")
		return "Done."
	}
	r.dm(owner, "first")
	r.dm(owner, "second")
	bs := r.branches(site)
	if len(bs) != 2 || bs[1] != "main" {
		t.Fatalf("branches: %v", bs)
	}
	if got := r.hub(site, "show", bs[0]+":page.md"); got != "live\nmore\nmore" {
		t.Fatalf("follow-up has %q", got)
	}
	if r.calls[1].resume != "conv-1" {
		t.Fatal("the follow-up didn't continue the conversation")
	}
	// Once merged, or after a quiet spell, work starts from the live site.
	r.hub(site, "update-ref", "refs/heads/main", bs[0])
	r.dm(owner, "third")
	for _, l := range r.lanes {
		l.c.Last = time.Now().Add(-branchIdle - time.Minute)
	}
	r.edit = func(dir string) string {
		if got := read(t, filepath.Join(dir, site, "page.md")); got != "live\nmore\nmore\n" {
			t.Errorf("after a quiet spell the page is %q", got)
		}
		return "Hi."
	}
	r.dm(owner, "fourth")
	has(t, r.calls[3].prompt, "reset to their live versions")
}

func TestWorkflowFilesAreNotPushed(t *testing.T) {
	r := newRig(t)
	r.edit = func(dir string) string {
		write(t, filepath.Join(dir, site, ".github/workflows/x.yml"), "on: push\n")
		return "Done."
	}
	has(t, r.dm(owner, "add a workflow"), "didn't push")
	if bs := r.branches(site); len(bs) != 1 {
		t.Fatalf("branches: %v", bs)
	}
}

func TestExpiredConversationStartsOver(t *testing.T) {
	r := newRig(t)
	r.dm(owner, "hello")
	r.work.Ask = func(_ context.Context, _, _, resume string, _ agents.Options) (string, string, error) {
		if resume != "" {
			return "", "", errors.New("claude: No conversation found with session ID: conv-1")
		}
		return "Fresh.", "conv-2", nil
	}
	has(t, r.dm(owner, "again"), "Fresh.")
}

func TestPhotosReachClaudeAndAreRemoved(t *testing.T) {
	r := newRig(t)
	m := r.msg(owner, "use this")
	m.Files = []connect.File{{Name: "../../a.png"}}
	r.edit = func(dir string) string {
		files, _ := filepath.Glob(filepath.Join(dir, ".inbox-*", "1.png"))
		if len(files) != 1 || read(t, files[0]) != "photo" {
			t.Errorf("photo files: %v", files)
		}
		return "Nice."
	}
	r.deliver(m)
	if left, _ := filepath.Glob(filepath.Join(r.calls[0].dir, ".inbox-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestFolderPerChat(t *testing.T) {
	r := newRig(t)
	r.dm(owner, "hello")
	r.group("G", "My Web", owner, "@dingo hello")
	r.group("H", "my web", owner, "@dingo hello")
	unnamed := r.groupMsg("I", "", owner, "@dingo hello")
	unnamed.Chat.Title = ""
	r.command(parseCommand("allow " + robin + " Robin"))
	r.command(parseCommand("allow " + sam + " Sam"))
	r.deliver(unnamed)
	want := []string{"Alex", "My Web", "my web 2", "Alex, Robin, Sam"}
	for i, w := range want {
		if got := filepath.Base(r.calls[i].dir); got != w {
			t.Errorf("chat %d is in %q, want %q", i, got, w)
		}
	}
}

func TestGroupRenameMovesEverything(t *testing.T) {
	r := newRig(t)
	r.edit = func(dir string) string {
		write(t, filepath.Join(dir, site, "page.md"), "one\n")
		return "Done."
	}
	first := r.groupMsg("G", "Old", owner, "@dingo hello")
	r.deliver(first)
	projects := filepath.Join(r.work.HomeIn(r.lanes["G"].c, "claude", ""), "projects")
	old := filepath.Join(projects, work.ClaudeSlug(filepath.Join(r.work.Ws, "Old")))
	write(t, filepath.Join(old, "conv-1.jsonl"), "talk")
	write(t, filepath.Join(old, "conv-1", "tool.txt"), "x")
	write(t, filepath.Join(old, "other.jsonl"), "someone else's")

	r.rename("G", "New")
	next := filepath.Join(projects, work.ClaudeSlug(filepath.Join(r.work.Ws, "New")))
	if util.Exists(filepath.Join(r.work.Ws, "Old")) || read(t, filepath.Join(r.work.Ws, "New", site, "page.md")) != "one\n" {
		t.Fatal("the folder didn't move")
	}
	if read(t, filepath.Join(next, "conv-1.jsonl")) != "talk" || !util.Exists(filepath.Join(next, "conv-1", "tool.txt")) {
		t.Fatal("the conversation didn't move")
	}
	if !util.Exists(filepath.Join(old, "other.jsonl")) {
		t.Fatal("another conversation was moved")
	}
	r.edit = nil
	r.deliver(inThread(first, r.groupMsg("G", "New", owner, "and now?")))
	last := r.calls[len(r.calls)-1]
	if filepath.Base(last.dir) != "New" || last.resume != "conv-1" {
		t.Fatalf("next request ran in %q, resuming %q", last.dir, last.resume)
	}
	if len(r.st.Chats) != 1 {
		t.Fatalf("%d chats, want 1", len(r.st.Chats))
	}
}

func TestRenameIsNoticedFromTheNextMessage(t *testing.T) {
	r := newRig(t)
	r.group("G", "Old", owner, "@dingo hello")
	r.group("G", "old", owner, "@dingo hello") // only the case changed
	r.group("G", "New", owner, "@dingo hello")
	if got := filepath.Base(r.calls[1].dir) + "," + filepath.Base(r.calls[2].dir); got != "old,New" {
		t.Fatalf("ran in %s", got)
	}
	entries, _ := os.ReadDir(r.work.Ws)
	if len(entries) != 1 {
		t.Fatalf("ws has %d folders, want 1", len(entries))
	}
}

func TestPersonRenameMovesTheirFolder(t *testing.T) {
	r := newRig(t)
	r.command(parseCommand("allow " + robin + " Nik"))
	r.dm(robin, "hello")
	r.command(parseCommand("allow " + robin + " Robin"))
	r.dm(robin, "hello")
	if got := filepath.Base(r.calls[1].dir); got != "Robin" || util.Exists(filepath.Join(r.work.Ws, "Nik")) {
		t.Fatalf("ran in %q", got)
	}
}

func TestInterruptedRenameIsFinished(t *testing.T) {
	for _, moved := range []bool{false, true} {
		r := newRig(t)
		r.group("G", "Old", owner, "@dingo hello")
		projects := filepath.Join(r.work.HomeIn(r.lanes["G"].c, "claude", ""), "projects")
		old := filepath.Join(projects, work.ClaudeSlug(filepath.Join(r.work.Ws, "Old")))
		write(t, filepath.Join(old, "conv-1.jsonl"), "talk")
		r.lanes["G"].c.Next, r.lanes["G"].c.Title = "New", "New"
		if moved { // the crash came after the folder moved
			if err := os.Rename(filepath.Join(r.work.Ws, "Old"), filepath.Join(r.work.Ws, "New")); err != nil {
				t.Fatal(err)
			}
		}
		r.group("G", "New", owner, "@dingo hello")
		c := r.lanes["G"].c
		next := filepath.Join(projects, work.ClaudeSlug(filepath.Join(r.work.Ws, "New")))
		if c.Dir != "New" || c.Next != "" || util.Exists(filepath.Join(r.work.Ws, "Old")) || !util.Exists(filepath.Join(next, "conv-1.jsonl")) {
			t.Fatalf("moved=%t: chat is %+v", moved, *c)
		}
	}
}

func TestRepliesAreRetriedUntilTheyGoOut(t *testing.T) {
	r := newRig(t)
	r.out.down = 3
	r.deliver(r.msg(owner, "ping"))
	eventually(t, "the reply", func() bool { return len(r.sent()) == 1 && r.jobs() == 0 })
	if r.out.again != 3 {
		t.Fatalf("the platform was told of %d retries, want 3", r.out.again)
	}
}

func TestRepliesAreGivenUpAfterADay(t *testing.T) {
	r := newRig(t)
	r.out.down = 1 << 30
	r.giveUp = 30 * time.Millisecond
	r.deliver(r.msg(owner, "ping"))
	if r.jobs() != 1 {
		t.Fatal("the message counted as done while its reply was failing")
	}
	eventually(t, "giving up", func() bool { return r.jobs() == 0 })
	if len(r.sent()) != 0 {
		t.Fatal("something was sent")
	}
}

func TestChatsRunInParallel(t *testing.T) {
	r := newRig(t)
	stuck, started := make(chan bool), make(chan bool, 1)
	normal := r.work.Ask
	r.work.Ask = func(ctx context.Context, dir, prompt, resume string, o agents.Options) (string, string, error) {
		if strings.Contains(prompt, "slow") {
			started <- true
			<-stuck
			return "Slow one done.", "conv-1", nil
		}
		return normal(ctx, dir, prompt, resume, o)
	}
	slow := r.groupMsg("A", "A", owner, "@dingo slow")
	r.handleMsg(slow)
	<-started
	r.handleMsg(r.groupMsg("A", "A", owner, "@dingo ping"))
	r.handleMsg(inThread(slow, r.groupMsg("A", "A", owner, "@dingo next")))
	r.handleMsg(r.groupMsg("B", "B", owner, "@dingo hello"))
	eventually(t, "answers during a slow request", func() bool { return len(r.sent()) == 2 })
	got := strings.Join(r.sent(), "\n")
	has(t, got, "G'day")
	has(t, got, "Hi.")
	r.tidy(time.Now().Add(365 * 24 * time.Hour))
	if !util.Exists(filepath.Join(r.work.Ws, "A")) {
		t.Fatal("a session was removed while in use")
	}
	close(stuck)
	r.wg.Wait()
	if n := len(r.sent()); n != 4 {
		t.Fatalf("%d replies, want 4", n)
	}
	last := r.calls[len(r.calls)-1]
	if !strings.Contains(last.prompt, "next") || last.resume != "conv-1" {
		t.Fatalf("the same chat's next request should run after the slow one: %+v", last)
	}
}

func TestRemoveCoversEveryChat(t *testing.T) {
	r := newRig(t)
	r.group("A", "A", owner, "@dingo auth "+secret)
	r.group("B", "B", owner, "@dingo auth "+secret)
	has(t, r.group("B", "B", sam, "@dingo ping"), "G'day")
	has(t, r.command(parseCommand("remove "+sam)), "Removed everywhere")
	if got := r.group("A", "A", sam, "@dingo ping") + r.group("B", "B", sam, "@dingo ping"); got != "" {
		t.Fatalf("still answered: %q", got)
	}
	has(t, r.group("A", "A", robin, "@dingo ping"), "G'day")
	has(t, r.command(parseCommand("remove "+sam)), "isn't approved")
}

func TestRestartPicksUpUnansweredMessages(t *testing.T) {
	r := newRig(t)
	normal := r.work.Ask
	r.work.Ask = func(context.Context, string, string, string, agents.Options) (string, string, error) {
		panic("Dingo stopped")
	}
	m := r.msg(owner, "hello")
	if got := r.deliver(m); got != "" || r.jobs() != 1 {
		t.Fatalf("got %q with %d waiting", got, r.jobs())
	}
	r.work.Ask = normal
	r.resume()
	r.wg.Wait()
	if len(r.sent()) != 1 || r.jobs() != 0 {
		t.Fatalf("sent %q, %d still waiting", r.sent(), r.jobs())
	}
	if got := r.deliver(m); got != "" {
		t.Fatalf("answered again when it was delivered again: %q", got)
	}
}

func TestRestartLimits(t *testing.T) {
	r := newRig(t)
	keep := func(runs int, age time.Duration, reply, text string) {
		r.saveJob(&job{Msg: r.msg(owner, text), At: time.Now().Add(-age), Runs: runs, Reply: reply})
	}
	keep(maxRuns, time.Hour, "", "crashes Dingo")
	keep(1, time.Hour, "Finished earlier.", "done")
	keep(1, 25*time.Hour, "", "too old")
	r.saveJob(&job{Msg: r.msg(robin, "hello"), At: time.Now()}) // approval was taken away since
	r.resume()
	r.wg.Wait()
	got := strings.Join(r.sent(), "\n")
	has(t, got, "cut off")
	has(t, got, "Finished earlier.")
	if len(r.sent()) != 2 || len(r.calls) != 0 || r.jobs() != 0 {
		t.Fatalf("sent %q, %d Claude runs, %d waiting", got, len(r.calls), r.jobs())
	}
}

func TestAPushedEditIsNotRepeatedAfterARestart(t *testing.T) {
	r := newRig(t)
	r.edit = func(dir string) string {
		write(t, filepath.Join(dir, site, "page.md"), "one\n")
		return "Fetched it!"
	}
	r.work.Preview = func(context.Context, string) bool { panic("Dingo stopped") }
	r.deliver(r.msg(owner, "change it"))
	has(t, strings.Join(r.sent(), ""), "Fetched it!\n\n"+"🐾 The preview is building.")
	r.work.Preview = func(context.Context, string) bool { return true }
	r.resume()
	r.wg.Wait()
	if len(r.calls) != 1 || len(r.branches(site)) != 2 {
		t.Fatalf("%d Claude runs, branches %v", len(r.calls), r.branches(site))
	}
	if got := r.sent(); len(got) != 1 || r.jobs() != 0 {
		t.Fatalf("sent %q, %d waiting", got, r.jobs())
	}
	has(t, r.sent()[0], "Fetched it!\n\n🐾 Preview: https://")
	r.out.fixed = true
	r.edit = func(dir string) string {
		write(t, filepath.Join(dir, site, "page.md"), "two\n")
		return "Again!"
	}
	r.dm(owner, "and again")
	r.out.mu.Lock()
	defer r.out.mu.Unlock()
	if got := r.out.sent[len(r.out.sent)-1]; !strings.HasPrefix(got, "Again!\n\n"+"🐾 The preview is building.") {
		t.Errorf("without edits it said %q", got)
	}
	has(t, strings.Join(r.out.told, "\n"), "🐾 Preview: https://")
}

// used sets when a chat was last used and gives it a conversation of n bytes.
func (r *rig) used(name string, ago time.Duration, n int) *work.Chat {
	r.t.Helper()
	for key, l := range r.lanes {
		if c := l.c; c.Dir == name {
			c.Used = time.Now().Add(-ago)
			c.Talks[c.Latest].ID = "conv-" + c.ID
			write(r.t, r.talk(c), strings.Repeat("x", n))
			r.publish(key, c)
			return c
		}
	}
	r.t.Fatalf("no chat in %q", name)
	return nil
}

func (r *rig) talk(c *work.Chat) string {
	return filepath.Join(r.work.HomeIn(c, "claude", c.Talks[c.Latest].Account), "projects", work.ClaudeSlug(r.work.Root(c)), c.Talks[c.Latest].ID+".jsonl")
}

func TestOldSessionsAreRemoved(t *testing.T) {
	r := newRig(t)
	const day = 24 * time.Hour
	r.group("A", "Old", owner, "@dingo auth "+secret)
	r.group("A", "Old", sam, "@dingo hello")
	r.group("B", "Recent", owner, "@dingo hello")
	old, recent := r.used("Old", 31*day, 10), r.used("Recent", 29*day, 10)
	talk, id := r.talk(old), old.ID
	r.tidy(time.Now())
	if util.Exists(filepath.Join(r.work.Ws, "Old")) || util.Exists(filepath.Join(r.work.GitDirs, id)) || util.Exists(talk) {
		t.Fatal("the old session is still on disk")
	}
	if !util.Exists(filepath.Join(r.work.Ws, "Recent", site)) || !util.Exists(r.talk(recent)) {
		t.Fatal("the recent session was removed")
	}
	// The people in the chat keep their access and start a new conversation.
	r.group("A", "Old", sam, "@dingo hello")
	last := r.calls[len(r.calls)-1]
	if last.resume != "" || !util.Exists(filepath.Join(last.dir, secret, "page.md")) || util.Exists(filepath.Join(last.dir, site)) {
		t.Fatalf("the chat came back as %+v", last)
	}
}

func TestOldestSessionsGoWhenSpaceRunsOut(t *testing.T) {
	r := newRig(t)
	for _, name := range []string{"One", "Two", "Three"} {
		r.group(name, name, owner, "@dingo hello")
	}
	r.used("Two", 3*time.Hour, 1<<20)
	r.used("One", 2*time.Hour, 1<<20)
	r.used("Three", time.Hour, 1<<20)
	r.limit = work.Size(filepath.Dir(r.work.Ws)) - 1 // one byte too little
	r.tidy(time.Now())
	var left []string
	for _, name := range []string{"One", "Two", "Three"} {
		if util.Exists(filepath.Join(r.work.Ws, name)) {
			left = append(left, name)
		}
	}
	if got := strings.Join(left, " "); got != "One Three" {
		t.Fatalf("left %q, want only the least recently used one gone", got)
	}
}

func TestSessionsWithoutADateAreKept(t *testing.T) {
	r := newRig(t)
	r.dm(owner, "hello")
	r.used("Alex", 0, 1)
	for key, l := range r.lanes {
		l.c.Used = time.Time{}
		r.publish(key, l.c)
	}
	r.tidy(time.Now())
	if !util.Exists(filepath.Join(r.work.Ws, "Alex")) {
		t.Fatal("a session without a date was removed")
	}
}

func TestLongLogIsTrimmed(t *testing.T) {
	r := newRig(t)
	write(t, r.logPath, strings.Repeat("a", logLimit)+"the end")
	r.tidy(time.Now())
	if got := read(t, r.logPath); len(got) != logKeep || !strings.HasSuffix(got, "the end") {
		t.Fatalf("log is %d bytes", len(got))
	}
}

func (r *rig) settings(chat, file string) string { return filepath.Join(r.work.Chats, chat, file) }

func TestChatSettingsAreFiles(t *testing.T) {
	r := newRig(t)
	// Dingo learns about a group from any message in it.
	r.group("A", "Web", robin, "hi all")
	r.group("B", "Other", robin, "hi all")
	people := read(t, r.settings("Web", "people.yaml"))
	has(t, people, sam)
	has(t, people, "Alex")
	if got := r.group("A", "Web", sam, "@dingo hello"); got != "" {
		t.Fatalf("answered before being given access: %q", got)
	}
	// This is what Claude does in Alex's chat; the base branch may be left out.
	write(t, r.settings("Web", "access.yaml"), "repos:\n  Club/Secret: {}\npeople: [\""+sam+"\"]\n")
	write(t, r.settings("Web", "AGENTS.md"), "Always say please.\n")
	r.group("A", "Web", sam, "@dingo hello")
	if c := r.calls[0]; !strings.Contains(c.Rules, "Always say please.") || !util.Exists(filepath.Join(c.dir, secret, "page.md")) || util.Exists(filepath.Join(c.dir, site)) {
		t.Fatalf("the settings weren't used: %+v", c)
	}
	if got := r.group("A", "Web", robin, "@dingo hello") + r.group("B", "Other", sam, "@dingo hello"); got != "" {
		t.Fatalf("access is too wide: %q", got)
	}
	// They move with the group's name and outlive its session.
	r.rename("A", "Site")
	r.tidy(time.Now().Add(365 * 24 * time.Hour))
	r.group("A", "Site", sam, "@dingo hello")
	has(t, r.calls[1].Rules, "Always say please.")
	if util.Exists(r.settings("Web", "")) {
		t.Fatal("the old settings folder is still there")
	}
	// A broken file gives no access.
	write(t, r.settings("Site", "access.yaml"), "repos: [")
	if got := r.group("A", "Site", sam, "@dingo hello"); got != "" {
		t.Fatalf("a broken file gave access: %q", got)
	}
}

func TestAnotherGroupCantTakeAccessByName(t *testing.T) {
	r := newRig(t)
	r.group("A", "Web", owner, "@dingo auth "+secret)
	r.group("Z", "Web", sam, "hi")
	if got := r.group("Z", "Web", sam, "@dingo hello"); got != "" {
		t.Fatalf("a group with the same name got access: %q", got)
	}
	// Even if Dingo's memory of the first group is lost.
	r.st.Chats, r.lanes = map[string]*work.Chat{}, map[string]*lane{}
	if got := r.group("Y", "web", sam, "@dingo hello"); got != "" {
		t.Fatalf("a group took over old settings: %q", got)
	}
}

func TestSettingsAreOutOfReachOfRequests(t *testing.T) {
	r := newRig(t)
	r.group("A", "Web", owner, "@dingo auth "+site)
	r.group("A", "Web", sam, "@dingo hello")
	if rel, err := filepath.Rel(r.calls[0].dir, r.settings("Web", "AGENTS.md")); err == nil && filepath.IsLocal(rel) {
		t.Fatal("the settings are inside the folder Claude works in")
	}
}

func TestGuideIsOnlyForFullAccess(t *testing.T) {
	r := newRig(t)
	r.dm(owner, "hello")
	path, claude := filepath.Join(r.calls[0].dir, "AGENTS.md"), filepath.Join(r.calls[0].dir, "CLAUDE.md")
	if util.Exists(path) || util.Exists(claude) {
		t.Fatal("a limited chat got the guide")
	}
	r.full[owner] = true
	r.dm(owner, "hello")
	has(t, read(t, path), filepath.Dir(r.work.Ws)+"/bin/dingo allow")
	has(t, read(t, claude), "@AGENTS.md")
	write(t, path, "my own")
	r.dm(owner, "hello")
	if read(t, path) != "my own" {
		t.Fatal("an edited guide was overwritten")
	}
}

func TestFullAccessIsForDirectMessagesFromThatNumber(t *testing.T) {
	r := newRig(t)
	r.full[owner] = true
	r.command(parseCommand("allow " + robin + " Robin"))
	r.group("A", "Web", owner, "@dingo auth "+site)
	r.dm(owner, "do anything")
	r.dm(robin, "do anything")
	r.group("A", "Web", owner, "@dingo do anything")
	r.group("A", "Web", robin, "@dingo do anything")
	for i, want := range []bool{true, false, false, false} {
		if r.calls[i].Full != want {
			t.Errorf("request %d: full access %t, want %t", i, r.calls[i].Full, want)
		}
	}
	has(t, r.calls[0].Rules, "git@github.com:"+site)
}

func TestFullAccessFolderIsLeftAlone(t *testing.T) {
	r := newRig(t)
	r.full[owner] = true
	r.edit = func(dir string) string { write(t, filepath.Join(dir, "notes.txt"), "mine"); return "Done." }
	r.dm(owner, "take notes")
	r.edit = nil
	r.dm(owner, "hello")
	r.limit = 1
	r.tidy(time.Now().Add(365 * 24 * time.Hour))
	if read(t, filepath.Join(r.calls[0].dir, "notes.txt")) != "mine" || len(r.branches(site)) != 1 {
		t.Fatal("Dingo touched a folder with full access")
	}
}

func TestFullAccessWorkIsNotRepeated(t *testing.T) {
	r := newRig(t)
	r.full[owner] = true
	normal := r.work.Ask
	r.work.Ask = func(context.Context, string, string, string, agents.Options) (string, string, error) {
		panic("Dingo stopped")
	}
	r.dm(owner, "delete the old files")
	r.work.Ask = normal
	r.resume()
	r.wg.Wait()
	has(t, strings.Join(r.sent(), ""), "cut off partway")
	if len(r.calls) != 0 {
		t.Fatal("it ran again")
	}
}

func TestNumbersCanBeWrittenAnyWay(t *testing.T) {
	for in, want := range map[string]string{
		"allow (555) 000-0002 Robin F":  "allow " + robin + " Robin F",
		"Allow 5550000002 Robin":        "allow " + robin + " Robin",
		"allow +1 555 000 0002, Robin":  "allow " + robin + " Robin",
		"allow +44 20 7946 0958 Sam":    "allow +442079460958 Sam",
		"allow Robin@Example.com Robin": "allow robin@example.com Robin",
		"remove 555-000-0002":           "remove " + robin + " ",
		"LIST":                          "list  ",
		"allow people to sign up":       "  ",
		"remove 3 photos from the page": "  ",
		"allow 5550000002":              "  ",
		"list the pages":                "  ",
	} {
		verb, handle, name := parseCommand(in)
		if got := verb + " " + handle + " " + name; got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
