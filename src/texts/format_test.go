package texts

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var tags = regexp.MustCompile(`</?(b|i|s)>`)

// visible is what a phone shows of the HTML.
func visible(markup string) string {
	return html.UnescapeString(tags.ReplaceAllString(strings.ReplaceAll(markup, "<br>", "\n"), ""))
}

func TestRender(t *testing.T) {
	for in, want := range map[string][2]string{
		"**Done!** It is *big* now":      {"Done! It is big now", "<b>Done!</b> It is <i>big</i> now"},
		"- one\n* **two**":               {"• one\n• two", "• one<br>• <b>two</b>"},
		"5*3*2, a * b * c, 2 ** 3 ** 4":  {"5*3*2, a * b * c, 2 ** 3 ** 4", "5*3*2, a * b * c, 2 ** 3 ** 4"},
		"farm_fling_spam and _really_":   {"farm_fling_spam and really", "farm_fling_spam and <i>really</i>"},
		"[site](https://a.com/x_y?b=*c)": {"site: https://a.com/x_y?b=*c", "site: https://a.com/x_y?b=*c"},
		"https://b.dev/_a_/*b*":          {"https://b.dev/_a_/*b*", "https://b.dev/_a_/*b*"},
		"## Title\ntext":                 {"Title\ntext", "<b>Title</b><br>text"},
		"```js\na_b * 2\n```\n`x **y**`": {"a_b * 2\nx **y**", "a_b * 2<br>x **y**"},
		"a < b & ~~old~~":                {"a < b & old", "a &lt; b &amp; <s>old</s>"},
		"**all *of* it**":                {"all of it", "<b>all <i>of</i> it</b>"},
		"<script>":                       {"<script>", "&lt;script&gt;"},
		"":                               {"", ""},
	} {
		if plain, markup := Render(in); plain != want[0] || markup != want[1] {
			t.Errorf("%q:\n got %q, %q\nwant %q, %q", in, plain, markup, want[0], want[1])
		}
	}
}

func TestSplitAnswer(t *testing.T) {
	for in, want := range map[string][]TextPart{
		"One":                               {{"One", 0}},
		"One\n---\nTwo\n\n-----\n":          {{"One", 0}, {"Two", 0}},
		"REPLY 3\nhey\n---\nREPLY #12: yo":  {{"hey", 3}, {"yo", 12}},
		"REPLY 3 people came":               {{"REPLY 3 people came", 0}},
		"a --- b":                           {{"a --- b", 0}},
		"---":                               nil,
		"1\n---\n2\n---\n3\n---\n4\n---\n5": {{"1", 0}, {"2", 0}, {"3", 0}, {"4", 0}, {"5", 0}},
	} {
		if got := SplitAnswer(in); !slices.Equal(got, want) {
			t.Errorf("%q: got %v, want %v", in, got, want)
		}
	}
	if got := SplitAnswer(strings.Repeat("x\n---\n", 50)); len(got) > maxTexts {
		t.Errorf("%d texts from one answer", len(got))
	}
}

func TestLinksToFilesHere(t *testing.T) {
	if got, _ := Render("Changed [page.md](file:///private/x/page.md)."); got != "Changed page.md." {
		t.Errorf("got %q", got)
	}
}
