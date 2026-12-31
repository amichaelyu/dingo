package work

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/amichaelyu/dingo/src/texts"
	"github.com/amichaelyu/dingo/src/util"
)

// Everyone who may ask for changes to a repo may use the rest of GitHub for it
// too. Agents have no login there: they end an answer with a line that says
// what to do, and Dingo does it, as Michael. The words of the people in the
// chat have to call for it as well, so that nothing an agent reads in a file,
// an issue or on a web page can.

// order is one such line.
type order struct {
	verb   string
	repo   string // "" if the line names none
	number int    // of an issue or pull request
	text   string
	body   string // the lines below it, for an issue or pull request
}

const MaxLooks = 4 // lookups in one request

var (
	orderLine = regexp.MustCompile(`^[ \t]*(MERGE|UNDO|PR|ISSUE|COMMENT|CLOSE|DELETE BRANCH|LOOK)(?:[ \t]+([A-Za-z0-9-]+/[A-Za-z0-9_.-]+))?(?:[ \t]+#(\d+))?[ \t]*(?::[ \t]*(.*?))?[ \t]*$`)
	branchOK  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)

	// calls are the words that ask for each.
	calls = map[string]*regexp.Regexp{
		"MERGE":         regexp.MustCompile(`(?i)\b(merg(e|es|ed|ing)|ship|publish|live|deploy|launch|release|approved?|lgtm|(to|into|on) main)\b`),
		"UNDO":          regexp.MustCompile(`(?i)\b(undo|revert|unmerge|roll(ed|ing)? ?(it |that |this )?back|back out|(put|bring|change|take|switch)\b.{0,40}\b(back|down))\b`),
		"PR":            regexp.MustCompile(`(?i)\b(pull request|pull requests|prs?)\b`),
		"ISSUE":         regexp.MustCompile(`(?i)\b(issues?|bug|ticket|report)\b`),
		"COMMENT":       regexp.MustCompile(`(?i)\b(comment|reply|respond|answer|write|say|tell)\b`),
		"CLOSE":         regexp.MustCompile(`(?i)\b(clos(e|ed|ing)|resolved?)\b`),
		"DELETE BRANCH": regexp.MustCompile(`(?i)\b(delet(e|es|ing)|remove|clean ?up|prune|get rid of)\b`),
	}
)

// takeOrders splits an answer into its text and its orders.
func takeOrders(answer string) (text string, orders []order) {
	var keep []string
	var open *order // takes the lines below it as its body
	for _, line := range strings.Split(answer, "\n") {
		o, ok := parseOrder(line)
		switch {
		case ok:
			orders = append(orders, o)
			open = nil
			if o.verb == "ISSUE" || o.verb == "PR" {
				open = &orders[len(orders)-1]
			}
		case open != nil && !commitLine.MatchString(line):
			open.body += line + "\n"
		default:
			keep = append(keep, line)
		}
	}
	for i := range orders {
		orders[i].body = strings.TrimSpace(orders[i].body)
	}
	return strings.TrimSpace(strings.Join(keep, "\n")), orders
}

func parseOrder(line string) (o order, ok bool) {
	m := orderLine.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return o, false
	}
	o = order{verb: m[1], repo: RepoKey(m[2]), text: m[4]}
	o.number, _ = strconv.Atoi(m[3])
	switch o.verb {
	case "MERGE", "UNDO":
		if o.text != "" { // "MERGE: owner/name"
			o.repo, o.text = RepoKey(o.text), ""
			return o, o.repo != ""
		}
		return o, o.number == 0
	case "PR", "ISSUE", "DELETE BRANCH":
		return o, o.text != "" && o.number == 0
	case "COMMENT":
		return o, o.text != "" && o.number > 0
	case "CLOSE":
		return o, o.number > 0
	}
	return o, o.text != "" || o.number > 0 // LOOK
}

// CalledFor lists the orders that some words ask for.
func CalledFor(words string) (verbs []string) {
	for verb, call := range calls {
		if call.MatchString(words) {
			verbs = append(verbs, verb)
		}
	}
	return verbs
}

// Offers lists what an answer offers to do, so that "yes" is enough.
func Offers(reply string) []string {
	if !texts.Asks(reply) {
		return nil
	}
	return CalledFor(reply)
}

// target finds the repo an order is about.
func (c *Chat) target(o order) (name, problem string) {
	if o.repo != "" {
		if _, ok := c.Repos[o.repo]; !ok {
			return "", "I don't have " + o.repo + " in this chat."
		}
		return o.repo, ""
	}
	if len(c.Repos) == 1 {
		for name := range c.Repos {
			return name, ""
		}
	}
	if o.verb == "MERGE" || o.verb == "PR" { // the one with a change waiting, if that is clear
		for n := range c.Repos {
			if c.waiting(n) != "" {
				if name != "" {
					return "", "Which project do you mean?"
				}
				name = n
			}
		}
		if name != "" {
			return name, ""
		}
		return "", "There's no change waiting here."
	}
	return "", "Which project do you mean?"
}

// carryOut does one order and returns a line for the reply. merged is set if
// it put the waiting change on the main branch.
func (w *Worker) carryOut(ctx context.Context, c *Chat, name string, o order) (note string, merged bool, err error) {
	r := c.Repos[name]
	switch o.verb {
	case "MERGE":
		return w.merge(ctx, c, name)
	case "UNDO":
		note, err = w.undo(ctx, c, name)
		return note, false, err
	case "PR":
		branch := c.waiting(name)
		if branch == "" {
			return "There's no change waiting to open a pull request for.", false, nil
		}
		out, err := w.Gh(ctx, "pr", "create", "-R", name, "--head="+branch, "--base="+r.Base, "--title="+o.text, "--body="+o.body)
		return ghNote("🐾 Pull request: ", out, err), false, nil
	case "ISSUE":
		out, err := w.Gh(ctx, "issue", "create", "-R", name, "--title="+o.text, "--body="+o.body)
		return ghNote("🐾 Issue: ", out, err), false, nil
	case "COMMENT":
		out, err := w.Gh(ctx, "api", fmt.Sprintf("repos/%s/issues/%d/comments", name, o.number), "-f", "body="+o.text, "--jq", ".html_url")
		return ghNote("🐾 Comment: ", out, err), false, nil
	case "CLOSE":
		out, err := w.Gh(ctx, "api", "-X", "PATCH", fmt.Sprintf("repos/%s/issues/%d", name, o.number), "-f", "state=closed", "--jq", ".html_url")
		return ghNote("✅ Closed: ", out, err), false, nil
	case "DELETE BRANCH":
		if !branchOK.MatchString(o.text) || strings.Contains(o.text, "..") {
			return "That doesn't look like a branch.", false, nil
		}
		if o.text == r.Base {
			return "I won't delete " + r.Base + ", that's the live version.", false, nil
		}
		if _, err := w.Gh(ctx, "api", "-X", "DELETE", "repos/"+name+"/git/refs/heads/"+o.text); err != nil {
			return ghNote("", "", err), false, nil
		}
		if c.Ready[name] == o.text {
			delete(c.Ready, name)
		}
		if c.Heads[name] == o.text {
			delete(c.Heads, name)
		}
		return "✅ Deleted the branch " + o.text + ".", false, nil
	}
	return "", false, nil
}

func ghNote(label, out string, err error) string {
	if err != nil {
		log.Printf("github: %v", err)
		return "GitHub didn't do that: " + util.Short(err.Error(), 200)
	}
	return label + strings.TrimSpace(out)
}

// look answers a LOOK. What it returns was written by anyone, so the agent is
// told to take it as information.
func (w *Worker) look(ctx context.Context, c *Chat, name string, o order) string {
	var out string
	var err error
	list := func(kind string) (string, error) {
		return w.Gh(ctx, kind, "list", "-R", name, "--limit", "30", "--json", "number,title,author,url", "--jq", `.[] | "#\(.number) \(.title) (by \(.author.login)) \(.url)"`)
	}
	switch what := strings.ToLower(o.text); {
	case o.number > 0:
		path := fmt.Sprintf("repos/%s/issues/%d", name, o.number)
		out, err = w.Gh(ctx, "api", path, "--jq", `"#\(.number) \(.title) [\(.state)] by \(.user.login)\n\n\(.body // "")"`)
		if err == nil {
			var said string
			said, err = w.Gh(ctx, "api", path+"/comments", "--jq", `.[] | "\n--- \(.user.login):\n\(.body)"`)
			out += said
		}
	case what == "issues":
		out, err = list("issue")
	case what == "prs" || what == "pull requests":
		out, err = list("pr")
	case what == "branches":
		out, err = w.Gh(ctx, "api", "repos/"+name+"/branches?per_page=100", "--jq", ".[].name")
	case what == "history":
		out, err = w.git(ctx, c, name, "log", "-25", "--format=%h %ad %an: %s", "--date=short", "origin/"+c.Repos[name].Base)
	default:
		return "You can look at issues, prs, branches, history or a number like #12."
	}
	if err != nil {
		return "That failed: " + util.Short(err.Error(), 300)
	}
	if out = strings.TrimSpace(out); out == "" {
		return "There are none."
	}
	return util.Short(out, 12000)
}

// landed is a change that Dingo put on a main branch.
type landed struct {
	Commit string `json:"commit"`
	Branch string `json:"branch"`
}

// undo takes the last change that was merged from this chat off the main
// branch again, with a new commit.
func (w *Worker) undo(ctx context.Context, c *Chat, name string) (string, error) {
	base, done := c.Repos[name].Base, c.Landed[name]
	if len(done) == 0 {
		return "I haven't merged anything from this chat that I could undo.", nil
	}
	last := done[len(done)-1]
	for try := 1; ; try++ {
		if _, err := w.git(ctx, c, name, "fetch", "-q", "--prune", "--no-recurse-submodules", "origin"); err != nil {
			return "", err
		}
		if _, err := w.git(ctx, c, name, "checkout", "-q", "-f", "--detach", "origin/"+base); err != nil {
			return "", err
		}
		_, err := w.git(ctx, c, name, "revert", "--no-commit", "-m", "1", last.Commit)
		if err == nil {
			message := fmt.Sprintf("Undo \"Merge %s\"\n\nThis reverts commit %s.", last.Branch, last.Commit)
			_, err = w.git(ctx, c, name, "commit", "-q", "--no-verify", w.Sign(ctx), "-m", c.credit(message))
		}
		if err != nil {
			log.Printf("undoing: %v", err)
			w.git(ctx, c, name, "reset", "-q", "--hard")
			return "I couldn't undo that cleanly: " + base + " has changed since. Tell me what it should be and I'll change it.", nil
		}
		_, err = w.git(ctx, c, name, "push", "-q", "--no-verify", "--recurse-submodules=no", "origin", "HEAD:refs/heads/"+base)
		if err == nil {
			break
		}
		if try == 2 {
			log.Printf("undoing: %v", err)
			return "GitHub didn't let me change " + base + ", so someone needs to undo it there.", nil
		}
	}
	c.Landed[name] = done[:len(done)-1]
	delete(c.Heads, name) // the next change starts from the live version
	log.Printf("undid %s of %s", last.Branch, name)
	return fmt.Sprintf("✅ Undone. %s is back to how it was before that change.", base), nil
}

// RunGH runs GitHub's own program, which is signed in on this Mac.
func RunGH(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// The API puts its reason in the output.
		var said struct {
			Message string `json:"message"`
		}
		json.Unmarshal(out, &said)
		text := strings.TrimSpace(said.Message + " " + stderr.String())
		if text == "" {
			text = err.Error()
		}
		return "", errors.New(text)
	}
	return string(out), nil
}
