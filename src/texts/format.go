// Package texts turns an agent's answer into texts to send.
package texts

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// An agent's answer can be several texts, with "---" between them. One that
// starts with "REPLY 3" goes out as a reply to message 3. Each is in simple
// Markdown, which becomes plain text plus the same text in HTML.

const maxTexts = 6 // more than this and the rest stays together

// TextPart is one text of an answer. To is 0 if it isn't a reply to a message.
type TextPart struct {
	Text string
	To   int
}

var (
	splitLine = regexp.MustCompile(`(?m)^[ \t]*---+[ \t]*$`)
	replyLine = regexp.MustCompile(`^REPLY[ \t]+#?(\d+)[ \t]*(?::|\n|$)`)
)

func SplitAnswer(answer string) (parts []TextPart) {
	for _, s := range splitLine.Split(answer, maxTexts) {
		p := TextPart{Text: strings.TrimSpace(s)}
		if m := replyLine.FindStringSubmatch(p.Text); m != nil {
			p.To, _ = strconv.Atoi(m[1])
			p.Text = strings.TrimSpace(p.Text[len(m[0]):])
		}
		if p.Text != "" {
			parts = append(parts, p)
		}
	}
	return parts
}

var (
	// Agents may link to files here, which are no use on a phone.
	fileLink = regexp.MustCompile(`\[([^\]\n]+)\]\(file:[^\s)]*\)`)
	fence    = regexp.MustCompile("(?m)^[ \t]*```[^\n]*\n?")
	heading  = regexp.MustCompile(`^#{1,6}[ \t]+(.+?)[ \t]*#*$`)
	bullet   = regexp.MustCompile(`^([ \t]*)[-*+][ \t]+`)
	// In this order: code, links, addresses (which may hold * and _), then styles.
	inline = regexp.MustCompile("`([^`\n]+)`" +
		`|\[([^\]\n]+)\]\((https?://[^\s)]+)\)` +
		`|(https?://[^\s<>]+)` +
		`|\*\*(\S|\S[^\n]*?\S)\*\*` +
		`|~~(\S|\S[^\n]*?\S)~~` +
		`|\*([^\s*]|[^\s*][^*\n]*?[^\s*])\*`)
	underscored = regexp.MustCompile(`(^|[\s(])_(\S|\S[^_\n]*?\S)_($|[\s).,!?:;])`)
)

func wordAt(s string, i int) bool {
	return i >= 0 && i < len(s) && (s[i] == '_' || s[i] >= '0' && s[i] <= '9' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 'a' && s[i] <= 'z')
}

// Render turns simple Markdown into plain text, and the same text as HTML.
func Render(markdown string) (plain, markup string) {
	var p, h strings.Builder
	for i, line := range strings.Split(fileLink.ReplaceAllString(fence.ReplaceAllString(markdown, ""), "$1"), "\n") {
		if i > 0 {
			p.WriteString("\n")
			h.WriteString("<br>")
		}
		if m := heading.FindStringSubmatch(line); m != nil {
			line = "**" + strings.ReplaceAll(m[1], "**", "") + "**"
		}
		line = bullet.ReplaceAllString(line, "$1• ")
		renderLine(line, &p, &h)
	}
	return p.String(), h.String()
}

func renderLine(s string, p, h *strings.Builder) {
	text := func(s string) {
		p.WriteString(s)
		h.WriteString(html.EscapeString(s))
	}
	styled := func(tag, s string) {
		h.WriteString("<" + tag + ">")
		renderLine(s, p, h)
		h.WriteString("</" + tag + ">")
	}
	underscores := func(s string) {
		for {
			m := underscored.FindStringSubmatchIndex(s)
			if m == nil {
				text(s)
				return
			}
			text(s[:m[3]])
			styled("i", s[m[4]:m[5]])
			s = s[m[6]:]
		}
	}
	for {
		m := inline.FindStringSubmatchIndex(s)
		if m == nil {
			underscores(s)
			return
		}
		if m[14] >= 0 && (wordAt(s, m[0]-1) || wordAt(s, m[1])) { // 5*3*2
			underscores(s[:m[0]+1])
			s = s[m[0]+1:]
			continue
		}
		underscores(s[:m[0]])
		group := func(n int) string { return s[m[2*n]:m[2*n+1]] }
		switch {
		case m[2] >= 0:
			text(group(1))
		case m[4] >= 0:
			if group(2) != group(3) {
				renderLine(group(2), p, h)
				text(": ")
			}
			text(group(3))
		case m[8] >= 0:
			text(group(4))
		case m[10] >= 0:
			styled("b", group(5))
		case m[12] >= 0:
			styled("s", group(6))
		default:
			styled("i", group(7))
		}
		s = s[m[1]:]
	}
}

// Asks reports whether a reply ends with a question.
func Asks(reply string) bool {
	i := strings.LastIndex(reply, "?")
	return i >= 0 && !strings.ContainsFunc(reply[i:], func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}
