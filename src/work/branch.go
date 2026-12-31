package work

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dingo/src/util"
)

// Preview addresses are made of the branch name, and some hosts cut that off
// after 28 characters.
const maxBranch = 28

var notInBranch = regexp.MustCompile(`[^a-z0-9]+`)

// branchName turns what a change does into a branch name: "Add photos to the
// gallery" is add-photos-to-gallery.
func branchName(summary string) string {
	summary = strings.NewReplacer("'", "", "’", "").Replace(strings.ToLower(summary))
	name := ""
	for _, word := range strings.Fields(notInBranch.ReplaceAllString(summary, " ")) {
		if word == "the" || word == "a" || word == "an" {
			continue
		}
		if name == "" {
			name = word[:min(len(word), maxBranch)]
		} else if len(name)+1+len(word) <= maxBranch {
			name += "-" + word
		} else {
			break
		}
	}
	for _, end := range []string{"-to", "-on", "-in", "-of", "-for", "-and", "-with", "-from", "-at", "-by"} {
		name = strings.TrimSuffix(name, end)
	}
	if name == "" || name == "head" {
		return "update"
	}
	return name
}

// sameBranch is the branch that the last commit continues, or empty.
func (w *Worker) sameBranch(ctx context.Context, c *Chat, name string) string {
	branch := c.Heads[name]
	if branch == "" {
		return ""
	}
	parent, err := w.git(ctx, c, name, "rev-parse", "HEAD^")
	if err != nil {
		return ""
	}
	// prepare starts elsewhere once the branch is merged or gone.
	if tip, err := w.git(ctx, c, name, "rev-parse", "-q", "--verify", "origin/"+branch); err != nil || tip != parent {
		return ""
	}
	return branch
}

// Shows waits until a preview shows its change. The address of one that was there before answers
// all along, so for that it goes by what the host reports to GitHub about the commit.
func (w *Worker) Shows(ctx context.Context, p Preview) bool {
	if p.Commit == "" || w.Gh == nil {
		return w.Preview(ctx, p.URL)
	}
	for {
		out, err := w.Gh(ctx, "api", "repos/"+p.Repo+"/commits/"+p.Commit+"/check-runs", "--jq", `.check_runs[] | select(.conclusion == "success") | .output.summary`)
		if err != nil {
			log.Printf("looking for the preview of %s: %v", p.Repo, err)
		} else if strings.Contains(out, p.URL) {
			return p.Live || w.Preview(ctx, p.URL)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(5 * time.Second):
		}
	}
}

// live is the live site after its main branch got the commit that is checked out, or empty if
// nothing says who builds it.
func (w *Worker) live(ctx context.Context, c *Chat, name string) (p Preview) {
	_, host, _ := strings.Cut(c.Repos[name].Preview, "{branch}")
	host, _, _ = strings.Cut(host, "/")
	commit, err := w.git(ctx, c, name, "rev-parse", "HEAD")
	if host == "" || err != nil {
		return p
	}
	return Preview{URL: host, Repo: name, Commit: commit, Live: true}
}

// Updates is whether the preview's address showed an earlier change before.
func (p Preview) Updates() bool { return p.Commit != "" }

// freeBranch is a branch name for a change that nothing uses yet. A preview
// can outlive its branch, and would pass for the new one.
func (w *Worker) freeBranch(ctx context.Context, c *Chat, name, summary string) (string, error) {
	if _, err := w.git(ctx, c, name, "fetch", "-q", "--prune", "--no-recurse-submodules", "origin"); err != nil {
		return "", err
	}
	stem := branchName(summary)
	for n := 1; n < 100; n++ {
		branch := stem
		if n > 1 {
			end := fmt.Sprintf("-%d", n)
			branch = strings.TrimRight(stem[:min(len(stem), maxBranch-len(end))], "-") + end
		}
		// This also finds branches under it, such as fix/header for fix.
		used, err := w.git(ctx, c, name, "for-each-ref", "--ignore-case", "refs/remotes/origin/"+branch)
		if err != nil {
			return "", err
		}
		link := c.Repos[name].Preview
		if used == "" && (link == "" || w.Up == nil || !w.Up(ctx, strings.ReplaceAll(link, "{branch}", branch))) {
			return branch, nil
		}
	}
	return "change-" + time.Now().Format("0102-150405"), nil
}

// Sign is the option that makes git sign a commit, if this user's own git
// settings say to sign with an SSH key and that key can be used without asking.
func (w *Worker) Sign(ctx context.Context) string {
	const no = "--no-gpg-sign"
	setting := func(kind, key string) string {
		out, _ := exec.CommandContext(ctx, "git", "config", "--global", "--type="+kind, key).Output()
		return strings.TrimSpace(string(out))
	}
	key := setting("path", "user.signingkey")
	if setting("bool", "commit.gpgsign") != "true" || setting("path", "gpg.format") != "ssh" || !filepath.IsAbs(key) {
		return no
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	try := exec.CommandContext(ctx, sshKeygen, "-Y", "sign", "-n", "git", "-f", key)
	try.Stdin = strings.NewReader("test")
	try.Env = append(os.Environ(), "SSH_ASKPASS=/usr/bin/false", "SSH_ASKPASS_REQUIRE=force")
	if out, err := try.CombinedOutput(); err != nil {
		log.Printf("not signing, the key can't be used: %v: %s", err, util.Short(strings.TrimSpace(string(out)), 200))
		return no
	}
	return "-S" + key
}

const sshKeygen = "/usr/bin/ssh-keygen"

// credit adds who asked to a commit message, as every commit is made and
// signed as the owner.
func (c *Chat) credit(message string) string {
	if c.By == "" {
		return message
	}
	return message + "\n\nRequested-by: " + c.By
}
