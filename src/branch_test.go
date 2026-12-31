package dingo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBranchNames(t *testing.T) {
	for summary, want := range map[string]string{
		"Add photos to the gallery":                          "add-photos-to-gallery",
		"Shorten the intro on the gallery page": "shorten-intro-on-gallery",
		"Fix Michael's typo":                                 "fix-michaels-typo",
		"更新":                                                 "update",
	} {
		if got := branchName(summary); got != want || len(got) > maxBranch {
			t.Errorf("%q is %q, want %q", summary, got, want)
		}
	}
}

func TestBranchesOfOldPreviewsAreSkipped(t *testing.T) {
	r := newRig(t)
	r.work.up = func(_ context.Context, url string) bool { return url == "https://new-page.example.com" }
	r.answering("one", "Changed.\nCOMMIT: New page")
	has(t, r.dm(owner, "change it"), "https://new-page-2.example.com")
}

func TestCommitsAreSigned(t *testing.T) {
	r := newRig(t)
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	sh(t, dir, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
	write(t, filepath.Join(dir, "settings"), "[user]\nname = T\nemail = t@example.com\nsigningkey = "+key+".pub\n[commit]\ngpgsign = true\n[gpg]\nformat = ssh\n")
	write(t, filepath.Join(dir, "allowed"), "t@example.com "+read(t, key+".pub"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, "settings"))
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@example.com")
	}
	r.answering("one", "Changed.\nCOMMIT: New page")
	r.dm(owner, "change it")
	r.answering("", "Sure.\nMERGE")
	has(t, r.dm(owner, "merge it"), "Merged into main")
	r.answering("", "Sure.\nUNDO")
	r.dm(owner, "undo that")
	out, err := exec.Command("git", "-C", r.work.remote+site+".git", "-c", "gpg.ssh.allowedSignersFile="+filepath.Join(dir, "allowed"), "log", "-3", "--topo-order", "--format=%G?", "main").Output()
	if got := strings.Fields(string(out)); err != nil || !slices.Equal(got, []string{"G", "G", "G"}) {
		t.Errorf("signatures of the undo, merge and change: %q, %v", got, err)
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if got := r.work.sign(context.Background()); got != "--no-gpg-sign" {
		t.Errorf("without its key: %q", got)
	}
}

func TestCommitsSayWhoAsked(t *testing.T) {
	r := newRig(t)
	r.group("G", "Web", owner, "@dingo auth "+site)
	r.answering("zero", "Changed.\nCOMMIT: Old page")
	r.group("G", "Web", robin, "@dingo change it")
	if got := r.hub(site, "log", "-1", "--format=%B", "old-page"); got != "Old page" {
		t.Errorf("without a name: %q", got)
	}
	if _, err := r.people.allow(robin, "Robin"); err != nil {
		t.Fatal(err)
	}
	last := func() string { return r.hub(site, "log", "-1", "--format=%B", "main") }
	const line = "Requested-by: Robin"
	r.answering("one", "Changed.\nCOMMIT: New page")
	r.group("G", "Web", robin, "@dingo change it")
	has(t, r.hub(site, "log", "-1", "--format=%B", "new-page"), line)
	r.answering("", "Sure.\nMERGE")
	r.group("G", "Web", robin, "@dingo merge it")
	has(t, last(), "Merge new-page\n\n"+line)
	r.answering("", "Sure.\nUNDO")
	r.group("G", "Web", robin, "@dingo undo that")
	has(t, last(), line)
	r.live("live")
	if strings.Contains(r.hub(site, "log", "--all", "--format=%B"), strings.TrimPrefix(robin, "+")) {
		t.Error("a phone number is in the repo")
	}
	if got := r.dingo.requester(owner); got != "" {
		t.Errorf("the owner is credited as %q", got)
	}
}
