package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// repo is one GitHub project, keyed everywhere by lowercase "owner/name".
type repo struct {
	Base    string `yaml:"base,omitempty"`
	Preview string `yaml:"preview,omitempty"` // {branch} is replaced
}

var repoName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*/[a-z0-9_.-]*[a-z0-9_-][a-z0-9_.-]*$`)

// repoKey turns "Owner/Name" or a GitHub link into a key, or "" if it is neither.
func repoKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "github.com/")
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
	if !repoName.MatchString(s) {
		return ""
	}
	return s
}

// chat is one conversation's Claude session and the branches it has pushed.
type chat struct {
	ID      string            `json:"id"`                // never changes; names the git directories
	Title   string            `json:"title"`             // folder name before any " 2"
	Dir     string            `json:"dir"`               // folder in ws/
	Next    string            `json:"next,omitempty"`    // set while the folder is being renamed
	Claude  string            `json:"claude,omitempty"`  // from before talks; see upgrade
	Talks   map[string]*talk  `json:"talks,omitempty"`   // by the message that started each
	Threads map[string]string `json:"threads,omitempty"` // first message of a thread -> talk
	Latest  string            `json:"latest,omitempty"`  // talk used last
	Choice  string            `json:"choice,omitempty"`  // agent Michael chose for this chat
	Name    string            `json:"name"`              // branch name stem
	Pushes  int               `json:"pushes"`            // each push gets a new branch, so its own preview
	Heads   map[string]string `json:"heads"`             // repo -> last pushed branch
	Last    time.Time         `json:"last"`              // last request finished
	Used    time.Time         `json:"used"`              // last message handled

	// Full is set for a chat with unlimited access. Its folder may hold work
	// that exists nowhere else, so it is never removed.
	Full bool `json:"full,omitempty"`

	repos map[string]repo // what the current request works on
}

func (c *chat) clone() *chat {
	copied := *c
	copied.Heads, copied.Threads, copied.Talks = maps.Clone(c.Heads), maps.Clone(c.Threads), map[string]*talk{}
	for key, t := range c.Talks {
		one := *t
		copied.Talks[key] = &one
	}
	return &copied
}

// upgrade turns the one conversation a chat used to have into a talk.
func (c *chat) upgrade() {
	if c.Claude != "" {
		c.Talks = map[string]*talk{"first": {Agent: "claude", ID: c.Claude, Used: c.Used}}
		c.Claude, c.Latest = "", "first"
	}
}

// newBranch makes the next change start from the live site.
func (c *chat) newBranch() {
	c.Name, c.Pushes, c.Heads = "dingo-"+time.Now().Format("0102-150405"), 0, nil
}

// voice is how Dingo talks, in every chat.
const voice = `- You're an Australian dingo, and you text like one: laid-back, dry, a bit cheeky, quick and loyal. Easy Aussie talk ("g'day", "no worries", "too easy", "reckon", "she'll be right"), one or two touches per message, 🐾 now and then. Vary it, don't lay it on thick, and never act like a pet: no woofs or tail wags. You can rib people gently, but never be rude.
- The useful information comes first and stays clear. When something went wrong or matters, say so plainly and leave the jokes out.
- The voice is only for your texts. Never put it in projects, files or commit messages.`

// texting is how an answer becomes texts, see format.go.
const texting = `- Your final answer is sent as a text message, so make it easy to read on a phone: short sentences, and a blank line between separate points. Where it helps, use **bold** for what matters most, *italics*, and "- " for lists. No headings, tables or code blocks.
- To send separate texts, put a line with only --- between them. Do that for separate things, not to chop up one answer. Usually one text is enough.
- Your name is added under your answer, so don't sign it.
- Messages to you are numbered. To reply to one in particular, such as an earlier one or when you answer several people, start a text with a line like REPLY 3. Leave that out otherwise.`

const claudeRules = `You are Dingo. You answer messages from people who maintain the projects in this folder. Each project is in <owner>/<name>; read its README first.
` + voice + `
- Make only the change asked for, and use any wording you are given exactly.
- You can edit files, run commands, search the web and open web pages. When you finish, your edits are pushed to a new branch and a preview link is added to your reply, so don't mention branches, commits or links.
- Nobody can answer a question tool or approve anything while you work. If a request is unclear, change nothing and make one short question your final answer. The reply comes as the next message.
- Your final answer is one to three short sentences, unless they ask for more.
` + texting + `
- If you changed files, end with a separate last line "COMMIT: <summary under 72 characters>".`

// options is how Claude is run for one request.
type options struct {
	rules string
	full  bool // every tool, no permission checks, the user's own settings

	agent *agent // nil means Claude
	home  string // where the agent keeps its login, if not in the usual place
	tmp   string // the chat's own temporary folder
	stale bool   // another talk has worked in the folder since this one did
}

func fullRules(repos map[string]repo) string {
	var list strings.Builder
	for _, name := range slices.Sorted(maps.Keys(repos)) {
		r := repos[name]
		fmt.Fprintf(&list, "\n- git@github.com:%s.git (main branch: %s", name, r.Base)
		if r.Preview != "" {
			fmt.Fprintf(&list, "; pushed branches get a preview at %s", r.Preview)
		}
		list.WriteString(")")
	}
	return `You are Dingo, Michael's assistant, answering their messages. This is their Mac and you have full access to it.
` + voice + `
- This folder is yours to work in and stays between messages. Clone projects into it when you need them. The usual ones:` + list.String() + `
- AGENTS.md here explains how to manage your other chats: who may ask, for which projects, and with what instructions.
- For a change to one of those projects, push a new branch and reply with its preview link, unless Michael says to push to the main branch.
` + texting + `
- Nobody can answer a question while you work. If you need one answered, finish your turn with it.`
}

type worker struct {
	ws, gitDirs string
	chats       string          // settings folders, see chats.go
	defaults    map[string]repo // for chats without repos of their own
	remote      string          // "git@github.com:"
	projects    string          // where Claude Code keeps those of chats with full access
	logins      string          // see logins.go
	home        string          // of the user
	tmp         string          // holds a temporary folder per chat
	passes      sync.Mutex      // guards passUntil, see pass.go
	passUntil   time.Time
	ask         func(ctx context.Context, dir, prompt, resume string, o options) (text, id string, err error)
	preview     func(ctx context.Context, url string) bool
}

func gitEnv() []string {
	return append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=20")
}

// find checks that a repo is reachable and returns it with its default branch.
func (w *worker) find(ctx context.Context, name string) (repo, error) {
	if r, ok := w.defaults[name]; ok {
		return r, nil
	}
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--symref", w.remote+name+".git", "HEAD")
	cmd.Env = gitEnv()
	out, err := cmd.Output()
	if err != nil {
		return repo{}, fmt.Errorf("I can't reach %s on GitHub", name)
	}
	line, _, _ := strings.Cut(string(out), "\n")
	ref, _, _ := strings.Cut(strings.TrimPrefix(line, "ref: "), "\t")
	base := strings.TrimPrefix(ref, "refs/heads/")
	if base == ref {
		return repo{}, fmt.Errorf("%s has no default branch yet", name)
	}
	return repo{Base: base}, nil
}

// tmpDir gives a chat its own temporary folder, so it needs no access to
// everyone's.
func (w *worker) tmpDir(c *chat) (string, error) {
	dir := filepath.Join(w.tmp, c.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

func (w *worker) root(c *chat) string { return filepath.Join(w.ws, c.Dir) }

func (w *worker) gitDir(c *chat, name string) string {
	return filepath.Join(w.gitDirs, c.ID, name+".git")
}

// dropRepos removes checkouts of repos this chat no longer has.
func (w *worker) dropRepos(c *chat, keep map[string]repo) error {
	base := filepath.Join(w.gitDirs, c.ID)
	dirs, err := filepath.Glob(filepath.Join(base, "*", "*.git"))
	if err != nil {
		return err
	}
	for _, d := range dirs {
		name, err := filepath.Rel(base, strings.TrimSuffix(d, ".git"))
		if err != nil {
			return err
		}
		if _, ok := keep[name]; !ok {
			if err := w.realDir(c, name); err != nil {
				return err
			}
			if err := os.RemoveAll(filepath.Join(w.root(c), name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// gitProfile is a sandbox in which git can't start other programs. If an agent
// manages to leave a repo of its own among the files, git reads that repo's
// settings, and some of them name a command to run.
var gitProfile = sync.OnceValues(func() (string, error) {
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		return "", fmt.Errorf("finding git: %w", err)
	}
	core, err := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	if err != nil {
		return "", err
	}
	path, err := exec.LookPath("git")
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	bin := filepath.Join(filepath.Dir(filepath.Dir(core)), "bin", "git")
	return fmt.Sprintf("(version 1)(allow default)(deny process-exec)(allow process-exec (literal %q) (literal %q) (literal %q) (subpath %q))", path, real, bin, core), nil
})

// realDir makes sure a project's folder is really in the workspace: git and
// deletions would follow a link that someone's agent left in its place.
func (w *worker) realDir(c *chat, name string) error {
	path := w.root(c)
	for _, part := range strings.Split(name, "/") {
		path = filepath.Join(path, part)
		if info, err := os.Lstat(path); err == nil && !info.IsDir() {
			os.Remove(path) // only the link itself, so the next request starts clean
			return fmt.Errorf("%s isn't a folder", path)
		}
	}
	return nil
}

func (w *worker) git(ctx context.Context, c *chat, name string, args ...string) (string, error) {
	// The git directory sits outside ws/ and hooks are off, so nothing written
	// in the workspace can change how git behaves.
	if err := w.realDir(c, name); err != nil {
		return "", err
	}
	full := append([]string{
		"--git-dir", w.gitDir(c, name),
		"--work-tree", filepath.Join(w.root(c), name),
		"-c", "core.hooksPath=/dev/null",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	if args[0] != "fetch" && args[0] != "push" { // those need ssh, and don't look at the files
		profile, err := gitProfile()
		if err != nil {
			return "", err
		}
		cmd = exec.CommandContext(ctx, "/usr/bin/sandbox-exec", append([]string{"-p", profile, "git"}, full...)...)
	}
	cmd.Dir = filepath.Join(w.root(c), name)
	cmd.Env = gitEnv()
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w: %s", args[0], name, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// prepare puts every repo at this chat's last pushed branch, or the base.
func (w *worker) prepare(ctx context.Context, c *chat) error {
	repos := c.repos
	if err := w.dropRepos(c, repos); err != nil {
		return err
	}
	for name, r := range repos {
		if err := w.realDir(c, name); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(w.root(c), name), 0o755); err != nil {
			return err
		}
		dir := w.gitDir(c, name)
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
				return err
			}
			if _, err := w.git(ctx, c, name, "init", "-q"); err != nil {
				return err
			}
			if _, err := w.git(ctx, c, name, "remote", "add", "origin", w.remote+name+".git"); err != nil {
				return err
			}
		}
		// Not every project ignores these.
		if err := os.MkdirAll(filepath.Join(dir, "info"), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "info", "exclude"), []byte("node_modules/\n.venv/\n.cache/\n"), 0o644); err != nil {
			return err
		}
		if _, err := w.git(ctx, c, name, "fetch", "-q", "--prune", "--no-recurse-submodules", "origin"); err != nil {
			return err
		}
		start := "origin/" + r.Base
		if b := c.Heads[name]; b != "" {
			// Once the branch is merged or deleted, continue from the base.
			if ahead, err := w.git(ctx, c, name, "cherry", start, "origin/"+b); err == nil && strings.Contains(ahead, "+ ") {
				start = "origin/" + b
			}
		}
		if _, err := w.git(ctx, c, name, "checkout", "-q", "-f", "--detach", start); err != nil {
			return err
		}
		if _, err := w.git(ctx, c, name, "clean", "-ffdxq"); err != nil {
			return err
		}
	}
	return nil
}

var lostTalk = regexp.MustCompile(`(?i)no conversation found|no rollout found|conversation .*not found`)

var commitLine = regexp.MustCompile(`(?m)^\s*COMMIT:\s*(.+?)\s*$`)

// do runs one request. It returns the text to send back and the previews that
// are being built.
func (w *worker) do(ctx context.Context, c *chat, t *talk, prompt string, o options) (reply string, previews []string, err error) {
	if !o.full {
		if err := w.prepare(ctx, c); err != nil {
			return "", nil, err
		}
	}
	if !o.full && t.ID != "" && len(c.Heads) == 0 {
		prompt = "(The projects have been reset to their live versions since your last change here. Earlier edits that nobody merged are not in these files.)\n\n" + prompt
	}
	if o.stale && t.ID != "" {
		prompt = "(Another session has worked in this folder since your last message, so files may have changed. Read them again before you edit.)\n\n" + prompt
	}
	text, id, err := w.ask(ctx, w.root(c), prompt, t.ID, o)
	if err != nil && t.ID != "" && lostTalk.MatchString(err.Error()) {
		// Agents delete old conversations after a while.
		text, id, err = w.ask(ctx, w.root(c), prompt, "", o)
	}
	if err != nil {
		return "", nil, err
	}
	t.ID = id
	if o.full {
		return strings.TrimSpace(text), nil, nil // Claude does its own git work
	}
	summary := "Update from Dingo"
	if m := commitLine.FindStringSubmatch(text); m != nil {
		summary = m[1]
	}
	reply = strings.TrimSpace(commitLine.ReplaceAllString(text, ""))

	repos := c.repos
	names := make([]string, 0, len(repos))
	for name := range repos {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		note, preview, err := w.push(ctx, c, name, summary)
		if err != nil {
			return "", nil, err
		}
		if note != "" {
			reply += "\n\n" + note
		}
		if preview != "" {
			previews = append(previews, preview)
		}
	}
	return strings.TrimSpace(reply), previews, nil
}

// push commits any changes in a repo to a new branch. It returns a
// line for the reply, or the address its preview will have.
func (w *worker) push(ctx context.Context, c *chat, name, summary string) (note, preview string, err error) {
	r := c.repos[name]
	if _, err := w.git(ctx, c, name, "add", "-A"); err != nil {
		return "", "", err
	}
	changed, err := w.git(ctx, c, name, "diff", "--cached", "--name-only", "--no-renames")
	if err != nil || changed == "" {
		return "", "", err
	}
	// Workflow files run on GitHub with the repo's secrets as soon as they are pushed.
	for _, f := range strings.Split(changed, "\n") {
		if strings.HasPrefix(strings.Trim(f, `"`), ".github/") {
			return "I didn't push this, because it changes GitHub workflow files. Someone needs to do that by hand.", "", nil
		}
	}
	if _, err := w.git(ctx, c, name, "commit", "-q", "--no-verify", "--no-gpg-sign", "-m", summary); err != nil {
		return "", "", err
	}
	branch := c.Name
	if c.Pushes > 0 {
		branch = fmt.Sprintf("%s-%d", c.Name, c.Pushes+1)
	}
	if _, err := w.git(ctx, c, name, "push", "-q", "--no-verify", "--recurse-submodules=no", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return "", "", err
	}
	c.Pushes++
	if c.Heads == nil {
		c.Heads = map[string]string{}
	}
	c.Heads[name] = branch
	log.Printf("pushed %s to %s: %s", name, branch, summary)
	if r.Preview == "" {
		return fmt.Sprintf("🐾 Changes: https://github.com/%s/compare/%s...%s", name, r.Base, branch), "", nil
	}
	return "", strings.ReplaceAll(r.Preview, "{branch}", branch), nil
}

// waitForPreview polls until the site answers. A password prompt (401) counts.
func waitForPreview(ctx context.Context, url string) bool {
	client := &http.Client{Timeout: 10 * time.Second}
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		if resp, err := client.Get(url); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusUnauthorized {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(5 * time.Second):
		}
	}
	return false
}
