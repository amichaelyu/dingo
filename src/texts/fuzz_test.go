package texts

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Run one with: go test -run '^$' -fuzz FuzzRender -fuzztime 30s

func FuzzRender(f *testing.F) {
	for _, s := range []string{"**a** *b* ~~c~~ `d` _e_", "[x](https://a.b/c_d)", "- a\n# b\n```\nc\n```", "***a***", "**a *b** c*", "5*3*2 https://x.y/*z*", "<b>&amp;", "\x00\xff*"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		plain, markup := Render(s)
		if utf8.ValidString(s) && visible(markup) != plain && !strings.Contains(plain, "\r") {
			t.Fatalf("the HTML shows %q, the text %q", visible(markup), plain)
		}
		if len(plain) > 4*len(s)+8 {
			t.Fatalf("%d bytes became %d", len(s), len(plain))
		}
		if strings.ContainsAny(tags.ReplaceAllString(strings.ReplaceAll(markup, "<br>", ""), ""), "<>") {
			t.Fatalf("a stray tag in %q", markup)
		}
		for _, tag := range []string{"b", "i", "s"} {
			if strings.Count(markup, "<"+tag+">") != strings.Count(markup, "</"+tag+">") {
				t.Fatalf("unbalanced %q", markup)
			}
		}
	})
}

func FuzzSplitAnswer(f *testing.F) {
	for _, s := range []string{"a\n---\nb", "REPLY 3\nhi", "REPLY 99999999999999999999: x", "---\n---", "REPLY 1", " --- "} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		parts := SplitAnswer(s)
		if len(parts) > maxTexts {
			t.Fatalf("%d texts", len(parts))
		}
		for _, p := range parts {
			if strings.TrimSpace(p.Text) == "" || !strings.Contains(s, p.Text) || p.To < 0 {
				t.Fatalf("part %+v", p)
			}
		}
	})
}
