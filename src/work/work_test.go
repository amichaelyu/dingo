package work

import (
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

func TestRepoKey(t *testing.T) {
	for in, want := range map[string]string{
		"Some-Org/Web-Site": "some-org/web-site", "https://github.com/a/b.git": "a/b",
		"github.com/a/b/": "a/b", "a": "", "a/b/c": "", "../x": "", "a/..": "", "-x/y": "", "a/b;rm": "",
	} {
		if got := RepoKey(in); got != want {
			t.Errorf("repoKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFolderName(t *testing.T) {
	for in, want := range map[string]string{
		"My Web": "My Web", "a/b:c": "a-b-c", "..": "chat", " .hidden ": "hidden", "\n": "chat", "Tree 🌲": "Tree 🌲",
		strings.Repeat("x", 100): strings.Repeat("x", 60),
	} {
		if got := folderName(in); got != want {
			t.Errorf("folderName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseOrders(t *testing.T) {
	for line, want := range map[string]order{
		"MERGE":                    {verb: "MERGE"},
		"MERGE: Club/Site":         {verb: "MERGE", repo: "club/site"},
		"UNDO club/site":           {verb: "UNDO", repo: "club/site"},
		"PR club/site: A: b":       {verb: "PR", repo: "club/site", text: "A: b"},
		"  CLOSE club/site #12  ":  {verb: "CLOSE", repo: "club/site", number: 12},
		"LOOK #3":                  {verb: "LOOK", number: 3},
		"DELETE BRANCH: dingo-1-2": {verb: "DELETE BRANCH", text: "dingo-1-2"},
	} {
		if got, ok := parseOrder(line); !ok || got != want {
			t.Errorf("%q: got %+v %t", line, got, ok)
		}
	}
	for _, line := range []string{"", "merge", "MERGE it", "PR", "PR: ", "CLOSE", "CLOSE: 12", "COMMENT #3", "COMMENT: hi", "MERGE: it all", "ISSUE #3: x", "LOOK", "MERGED"} {
		if o, ok := parseOrder(line); ok {
			t.Errorf("%q counts as %+v", line, o)
		}
	}
}

func TestMergeWords(t *testing.T) {
	for text, want := range map[string]string{"merge it": "MERGE", "Ship it!": "MERGE", "put it live": "MERGE", "push to main": "MERGE",
		"undo that": "UNDO", "roll it back": "UNDO", "put the header back": "UNDO", "open a PR": "PR", "file an issue": "ISSUE", "close #3": "CLOSE",
		"make it blue": "", "the main heading": "", "what is an emergency": "", "delivery": "", "add a back button": ""} {
		if got := strings.Join(CalledFor(text), " "); got != want {
			t.Errorf("%q calls for %q, want %q", text, got, want)
		}
	}
}
