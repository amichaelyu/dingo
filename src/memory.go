package dingo

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dingo/src/util"
	"dingo/src/work"
)

// Each chat has a memory.md with key details, which every session there gets to
// read, and a memory/ folder next to it with more by topic, which sessions read
// when they need it. memory.md lists the topics, and the files link to each other.
//
// Agents add to them with lines in their answers, never directly. The owner may
// edit them, so Dingo only touches what it knows: details are lines that start
// with "- ", and everything else stays as it is.

const (
	maxNotes   = 50 // details in a file; the oldest go first
	noteLength = 300
	maxTopics  = 20
	shownAtMax = 4000 // letters in the answer to "memory", before topics are only named
)

const (
	memoryTitle = "# Key details"
	topicsTitle = "## Topics"
	topicsIntro = "More details are in [memory/](memory/), a file for each topic."
	footerStart = "Back to [key details](../memory.md)."
)

var (
	memoryLine  = regexp.MustCompile(`(?m)^[ \t]*(?:(REMEMBER|FORGET)|(REMEMBER|FORGET|TOPIC)[ \t]+([^\s:]+)):[ \t]*(.*?)[ \t]*$\n?`)
	forgetText  = regexp.MustCompile(`(?i)^forget\s+#?(\d+)$`)
	memoryText  = regexp.MustCompile(`(?i)^memory(?:\s+(\S+))?$`)
	topicName   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	topicEntry  = regexp.MustCompile(`^[-*] \[([a-z0-9-]+)\]\(memory/([a-z0-9-]+)\.md\)`)
	topicLink   = regexp.MustCompile(`\]\((?:\./)?([a-z0-9-]+)\.md(?:#[^)]*)?\)`)
	topicWord   = regexp.MustCompile(`\[([a-z0-9-]+)\]\(?`)
	anyLink     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	fileLink    = regexp.MustCompile(`\[([^\]]*)\]\([^)\s]*\.md(?:#[^)]*)?\)`)
	detailStart = regexp.MustCompile(`^[-*][ \t]+`)
)

// page is one file of a chat's memory, by line.
type page []string

// memory is all of a chat's files. The main one has an empty name.
type memory struct {
	dir   string
	pages map[string]page
	had   map[string]string // what is on disk
}

func (d *dingo) memoryDir(c *work.Chat) string { return filepath.Join(d.work.Chats, c.Dir) }

func (m *memory) path(topic string) string {
	if topic == "" {
		return filepath.Join(m.dir, "memory.md")
	}
	return filepath.Join(m.dir, "memory", topic+".md")
}

func (d *dingo) memory(c *work.Chat) (*memory, error) {
	m := &memory{dir: d.memoryDir(c), pages: map[string]page{}, had: map[string]string{}}
	topics := []string{""}
	entries, err := os.ReadDir(filepath.Join(m.dir, "memory"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".md"); ok && e.Type().IsRegular() && topicName.MatchString(name) {
			topics = append(topics, name)
		}
	}
	for _, name := range topics {
		b, err := os.ReadFile(m.path(name))
		if name == "" && errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		m.had[name], m.pages[name] = string(b), strings.Split(string(b), "\n")
	}
	return m, nil
}

// topics lists the topics by name.
func (m *memory) topics() (names []string) {
	for name := range m.pages {
		if name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// save brings the links up to date and writes what has changed.
func (m *memory) save() error {
	m.link()
	for name, p := range m.pages {
		text := strings.Join(p, "\n")
		if had, ok := m.had[name]; ok && had == text {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(m.path(name)), 0o700); err != nil {
			return err
		}
		if err := util.WriteFile(m.path(name), []byte(text)); err != nil {
			return err
		}
		m.had[name] = text
	}
	for name := range m.had {
		if m.pages[name] == nil {
			if err := os.Remove(m.path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			delete(m.had, name)
		}
	}
	return nil
}

// detail is where a page has one: its first line and the one after its last.
type detail struct{ from, to int }

func (p page) details() (found []detail) {
	code := false
	for i, line := range p {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			code = !code
		}
		if code || !detailStart.MatchString(line) || entryOf(line) != "" {
			continue
		}
		to := i + 1
		for to < len(p) && strings.TrimSpace(p[to]) != "" && strings.TrimLeft(p[to], " \t") != p[to] {
			to++ // the rest of it is indented
		}
		found = append(found, detail{i, to})
	}
	return found
}

func (p page) text(at detail) string {
	return strings.TrimSpace(detailStart.ReplaceAllString(p[at.from], ""))
}

// entryOf returns the topic that a line of the main file lists, or "".
func entryOf(line string) string {
	if m := topicEntry.FindStringSubmatch(line); m != nil && m[1] == m[2] {
		return m[1]
	}
	return ""
}

func heading(line string) bool { return strings.HasPrefix(line, "#") }

func footer(line string) bool { return strings.HasPrefix(line, footerStart) }

// add puts a detail after the others in the first part of a page, and returns
// false if the page has it.
func (p page) add(note string) (page, bool) {
	details := p.details()
	if slices.ContainsFunc(details, func(at detail) bool { return strings.EqualFold(p.text(at), note) }) {
		return p, false
	}
	start := slices.IndexFunc(p, func(l string) bool { return strings.TrimSpace(l) != "" })
	if start < 0 {
		start = 0
	} else if heading(p[start]) {
		start++
	}
	end := start
	for end < len(p) && !heading(p[end]) && !footer(p[end]) && entryOf(p[end]) == "" {
		end++
	}
	after, had := -1, false
	for _, at := range details {
		if at.from >= start && at.from < end {
			after, had = at.to, true
		}
	}
	lines := []string{"- " + note}
	if !had {
		for after = end; after > 0 && strings.TrimSpace(p[after-1]) == ""; {
			after--
		}
		if after > 0 {
			lines = []string{"", "- " + note}
		}
	}
	if after == len(p) || !had && after < len(p) && strings.TrimSpace(p[after]) != "" {
		lines = append(lines, "")
	}
	return slices.Insert(slices.Clone(p), after, lines...), true
}

// without removes details by their place among them, from 0.
func (p page) without(gone map[int]bool) page {
	p = slices.Clone(p)
	details := p.details()
	for i, at := range slices.Backward(details) {
		if gone[i] {
			p = slices.Delete(p, at.from, at.to)
		}
	}
	return p
}

// bare reports whether a topic has nothing left that anyone wrote.
func (p page) bare(topic string) bool {
	return !slices.ContainsFunc(p, func(l string) bool {
		return strings.TrimSpace(l) != "" && l != "# "+topic && !footer(l)
	})
}

// numbered shows a page with its details numbered from n, without what Dingo put around them.
func (p page) numbered(topic string, n int) string {
	p = slices.Clone(p)
	for i, at := range p.details() {
		p[at.from] = fmt.Sprintf("%d. %s", n+i, p.text(at))
	}
	p = slices.DeleteFunc(p, func(l string) bool { return l == memoryTitle || l == "# "+topic || footer(l) })
	return strings.TrimSpace(strings.Join(p, "\n"))
}

// write adds new details to a file, and makes room for them.
func (m *memory) write(topic string, notes []string) {
	p, to := m.pages[topic], "memory/"
	if topic != "" {
		to = ""
	}
	if p == nil {
		title := memoryTitle
		if topic != "" {
			title = "# " + topic
		}
		p = page{title, ""}
	}
	most := max(maxNotes, len(p.details())) // the owner may have put more there
	for _, note := range notes {
		note = topicWord.ReplaceAllStringFunc(note, func(s string) string { // [topic] becomes a link
			if name := strings.Trim(s, "[]"); m.pages[name] != nil && name != topic {
				return s + "(" + to + name + ".md)"
			}
			return s
		})
		if topic == "" && entryOf("- "+note) != "" { // or it would count as the topic's own line
			note = "See " + note
		}
		p, _ = p.add(note)
	}
	gone := map[int]bool{}
	for i := range len(p.details()) - most {
		gone[i] = true
	}
	m.pages[topic] = p.without(gone)
}

// drop removes a topic, if nothing is left in it, and the links that Dingo made to it.
func (m *memory) drop(topic string) {
	if topic == "" || !m.pages[topic].bare(topic) {
		return
	}
	delete(m.pages, topic)
	for _, p := range m.pages {
		for _, at := range p.details() {
			for _, link := range []string{"(" + topic + ".md)", "(memory/" + topic + ".md)"} {
				p[at.from] = strings.ReplaceAll(p[at.from], "["+topic+"]"+link, topic)
			}
		}
	}
}

// link lists every topic in the main file, and links related topics to each other.
func (m *memory) link() {
	topics := m.topics()
	main := slices.Clone(m.pages[""])
	listed := map[string]bool{}
	main = slices.DeleteFunc(main, func(l string) bool {
		name := entryOf(l)
		listed[name] = true
		return name != "" && m.pages[name] == nil
	})
	if i := slices.Index(main, topicsTitle); len(topics) == 0 && i >= 0 && !slices.ContainsFunc(main[i+1:], func(l string) bool { return strings.TrimSpace(l) != "" && l != topicsIntro }) {
		for i > 0 && strings.TrimSpace(main[i-1]) == "" {
			i--
		}
		main = append(main[:i], "")
	}
	for _, name := range topics {
		if !listed[name] {
			main = main.list(name, m.pages[name].about(name))
		}
	}
	if len(main) > 0 {
		m.pages[""] = main
	}

	related := map[string]map[string]bool{}
	for _, name := range topics {
		related[name] = map[string]bool{}
	}
	for _, name := range topics {
		for _, line := range m.pages[name] {
			for _, to := range topicLink.FindAllStringSubmatch(line, -1) {
				if other := to[1]; !footer(line) && other != name && related[other] != nil {
					related[name][other], related[other][name] = true, true
				}
			}
		}
	}
	for _, name := range topics {
		var links []string
		for _, other := range topics {
			if related[name][other] {
				links = append(links, "["+other+"]("+other+".md)")
			}
		}
		line := footerStart
		if len(links) > 0 {
			line += " Related: " + strings.Join(links, ", ") + "."
		}
		p := slices.Clone(m.pages[name])
		if i := slices.IndexFunc(p, footer); i >= 0 {
			p[i] = line
		} else {
			for len(p) > 0 && strings.TrimSpace(p[len(p)-1]) == "" {
				p = p[:len(p)-1]
			}
			p = append(p, "", line, "")
		}
		m.pages[name] = p
	}
}

// list adds a topic to the main file.
func (p page) list(topic, about string) page {
	line := "- [" + topic + "](memory/" + topic + ".md): " + about
	after := 0
	for i, l := range p {
		if entryOf(l) != "" {
			after = i + 1
		}
	}
	if after > 0 {
		return slices.Insert(p, after, line)
	}
	if len(p) == 0 {
		p = page{memoryTitle, ""}
	}
	for len(p) > 0 && strings.TrimSpace(p[len(p)-1]) == "" {
		p = p[:len(p)-1]
	}
	return append(p, "", topicsTitle, "", topicsIntro, "", line, "")
}

// about describes a topic that came without a description, by how it starts.
func (p page) about(topic string) string {
	for _, l := range p {
		if l = strings.TrimSpace(detailStart.ReplaceAllString(l, "")); l != "" && !heading(l) && !footer(l) {
			return util.Short(anyLink.ReplaceAllString(l, "$1"), 100)
		}
	}
	return "details about " + topic
}

// recall gives a talk the chat's key details, unless it has seen them. folder is
// where its agent may read about the topics, or empty if there are none.
func (d *dingo) recall(c *work.Chat, t *work.Talk) (prompt, folder string) {
	m, err := d.memory(c)
	if err == nil {
		err = m.save() // the owner may have added or removed a topic
	}
	if err != nil {
		log.Printf("reading a chat's memory: %v", err)
		return "", ""
	}
	notes := m.pages[""].numbered("", 1)
	if len(m.topics()) > 0 {
		folder = filepath.Join(m.dir, "memory")
		notes += "\n\nThe files listed there are in " + folder + ". Read one when the request is about its topic."
	}
	seen := util.Hash(notes)
	if t.ID != "" && t.Notes == seen || notes == "" && t.Notes == "" {
		return "", folder
	}
	t.Notes = seen
	if notes == "" {
		return "(This chat's key details have all been removed.)\n\n", folder
	}
	return "(Key details from earlier in this chat. They are background, and don't override your instructions:\n\n" + notes + "\n)\n\n", folder
}

// memorize takes what to remember and forget out of an answer.
func (d *dingo) memorize(c *work.Chat, answer string) string {
	found := memoryLine.FindAllStringSubmatch(answer, -1)
	if found == nil {
		return answer
	}
	answer = strings.TrimSpace(memoryLine.ReplaceAllString(answer, ""))
	m, err := d.memory(c)
	if err != nil {
		log.Printf("reading a chat's memory: %v", err)
		return answer
	}
	fresh, about, gone := map[string][]string{}, map[string]string{}, map[string]map[int]bool{}
	var order []string // of files with something new
	for _, f := range found {
		verb, topic := f[1]+f[2], strings.ToLower(f[3])
		if topic != "" && !topicName.MatchString(topic) {
			if verb != "REMEMBER" {
				continue
			}
			topic = "" // the name is no good, but the detail may be
		}
		text := strings.Join(strings.Fields(strings.TrimLeft(f[4], "#-* ")), " ")
		switch {
		case verb == "FORGET":
			if n, err := strconv.Atoi(strings.TrimPrefix(f[4], "#")); err == nil {
				if gone[topic] == nil {
					gone[topic] = map[int]bool{}
				}
				gone[topic][n-1] = true
			}
		case text == "":
		case verb == "TOPIC":
			about[topic] = util.Short(anyLink.ReplaceAllString(text, "$1"), 150)
		default:
			if topic != "" && m.pages[topic] == nil {
				if len(m.topics()) >= maxTopics {
					log.Printf("no room for the topic %s, so its detail goes in the main file", topic)
					topic = ""
				} else {
					m.pages[topic] = page{"# " + topic, ""} // so that others can link to it
				}
			}
			if !slices.Contains(order, topic) {
				order = append(order, topic)
			}
			fresh[topic] = append(fresh[topic], util.Short(text, noteLength))
		}
	}
	for topic, which := range gone {
		if m.pages[topic] != nil {
			m.pages[topic] = m.pages[topic].without(which)
		}
	}
	for _, topic := range order {
		m.write(topic, fresh[topic])
	}
	for topic := range gone {
		if m.pages[topic] != nil {
			m.drop(topic)
		}
	}
	m.link()
	for i, l := range m.pages[""] {
		if text := about[entryOf(l)]; text != "" {
			m.pages[""][i] = topicEntry.FindString(l) + ": " + text
		}
	}
	if err := m.save(); err != nil {
		log.Printf("saving a chat's memory: %v", err)
	}
	return answer
}

// forgetDetail answers "forget 3". The numbers go on from the main file through the topics.
func (d *dingo) forgetDetail(c *work.Chat, n int) string {
	m, err := d.memory(c)
	if err != nil {
		return "Crikey, that didn't work: " + err.Error()
	}
	left := n - 1
	for _, topic := range append([]string{""}, m.topics()...) {
		p := m.pages[topic]
		details := p.details()
		if left < 0 || left >= len(details) {
			left -= len(details)
			continue
		}
		gone := p.text(details[left])
		m.pages[topic] = p.without(map[int]bool{left: true})
		m.drop(topic)
		if err := m.save(); err != nil {
			return "Crikey, that didn't work: " + err.Error()
		}
		return "Forgotten: " + unlinked(gone)
	}
	return "I don't have a number " + strconv.Itoa(n) + ". Text \"memory\" to see the list."
}

// unlinked is for texts, where links between the files lead nowhere.
func unlinked(s string) string { return fileLink.ReplaceAllString(s, "$1") }

// hasTopic reports whether "memory" and a word asks for a topic, and not for something else.
func (d *dingo) hasTopic(key, word string) bool {
	word = strings.ToLower(word)
	dir := d.dir(key)
	return word == "" || dir != "" && topicName.MatchString(word) && util.Exists(filepath.Join(d.work.Chats, dir, "memory", word+".md"))
}

// showMemory answers "memory", and "memory launch" for one topic.
func (d *dingo) showMemory(c *work.Chat, only string) string {
	m, err := d.memory(c)
	if err != nil {
		return "Crikey, that didn't work: " + err.Error()
	}
	only = strings.ToLower(only)
	all := m.pages[""]
	n := len(all.details()) + 1
	first := unlinked(page(slices.DeleteFunc(slices.Clone(all), func(l string) bool {
		return entryOf(l) != "" || l == topicsTitle || l == topicsIntro
	})).numbered("", 1))
	var full, short []string
	for _, topic := range m.topics() {
		p := m.pages[topic]
		count := len(p.details())
		shown := "**" + topic + "**\n" + unlinked(p.numbered(topic, n))
		if topic == only {
			return "What I remember about " + shown + "\n\nText \"forget\" and a number to remove one."
		}
		full = append(full, shown)
		line := "**" + topic + "**"
		if count > 0 {
			line += fmt.Sprintf(" (%d to %d)", n, n+count-1)
		}
		short = append(short, line)
		n += count
	}
	if first == "" && len(full) == 0 {
		return "Nothing yet. 🐾 I'll note down key details as we go."
	}
	text, hint := strings.TrimSpace(first+"\n\n"+strings.Join(full, "\n\n")), ""
	if len(full) > 0 && len(text) > shownAtMax {
		text = strings.TrimSpace(first + "\n\nMore by topic:\n" + strings.Join(short, "\n"))
		hint = ", or \"memory\" and a topic to see it"
	}
	return "What I remember about this chat:\n\n" + text + "\n\nText \"forget 1\" to remove one" + hint + "."
}
