package work

import (
	"path/filepath"
	"strings"
	"testing"
)

func FuzzOrders(f *testing.F) {
	for _, s := range []string{"ok\nMERGE", "PR: a\nb\n\nc\nCOMMIT: x", "CLOSE a/b #1", "LOOK: x", "ISSUE: a\nISSUE: b", "DELETE BRANCH: ../x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		text, orders := takeOrders(s)
		if _, again := takeOrders(text); len(again) > 0 {
			t.Fatalf("left %+v in %q", again, text)
		}
		for _, o := range orders {
			if o.verb == "" || o.number < 0 || strings.Contains(o.text, "\n") || (o.repo != "" && RepoKey(o.repo) != o.repo) {
				t.Fatalf("order %+v", o)
			}
		}
	})
}

func FuzzNames(f *testing.F) {
	for _, s := range []string{"../x", "a/b", "..", ".", "Book Club.🤑‼️🌟", "\x00", "https://github.com/A/b.git", "a/..", "x\u202e"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if n := folderName(s); n == "" || n == "." || n == ".." || strings.ContainsAny(n, "/\\\x00") || strings.HasPrefix(n, ".") || !filepath.IsLocal(n) {
			t.Fatalf("folder %q from %q", n, s)
		}
		if k := RepoKey(s); k != "" && (!filepath.IsLocal(k) || strings.Count(k, "/") != 1 || RepoKey(k) != k) {
			t.Fatalf("repo %q from %q", k, s)
		}
	})
}
