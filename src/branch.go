package dingo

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

// freeBranch is a branch name for a change that nothing uses yet. A preview
// can outlive its branch, and would pass for the new one.
func (w *worker) freeBranch(ctx context.Context, c *chat, name, summary string) (string, error) {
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
		link := c.repos[name].Preview
		if used == "" && (link == "" || w.up == nil || !w.up(ctx, strings.ReplaceAll(link, "{branch}", branch))) {
			return branch, nil
		}
	}
	return "change-" + time.Now().Format("0102-150405"), nil
}

// sign is the option that makes git sign a commit, if this user's own git
// settings say to sign with an SSH key and that key can be used without asking.
func (w *worker) sign(ctx context.Context) string {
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
		log.Printf("not signing, the key can't be used: %v: %s", err, short(strings.TrimSpace(string(out)), 200))
		return no
	}
	return "-S" + key
}

const sshKeygen = "/usr/bin/ssh-keygen"

// requester is how commits name whoever asked. It is "" for an owner, whose
// commits they are, and for people without a name: phone numbers and addresses
// stay out of repos.
func (d *dingo) requester(handle string) string {
	if d.owners[handleKey(handle)] {
		return ""
	}
	return d.people.called(handle)
}

// credit adds who asked to a commit message, as every commit is made and
// signed as the owner.
func (c *chat) credit(message string) string {
	if c.by == "" {
		return message
	}
	return message + "\n\nRequested-by: " + c.by
}
