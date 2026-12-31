package dingo

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Dingo asks people what to call them until they say. Names are only labels,
// in prompts and commits: what someone may do goes by their handle.

const askForName = "By the way, what should I call you?"

// nameLine is how an agent passes on a name that someone gave.
var nameLine = regexp.MustCompile(`(?m)^[ \t]*NAME:[ \t]*(.*?)[ \t]*$\n?`)

const nameNote = `(You don't know the name of whoever sent this. "` + askForName + `" may have been added under your last answer, so this could be their reply. If they say what to call them, end with the line NAME: <name>. Don't ask for it yourself.)

`

// realName tidies a name, or returns "" if it can't be one. Numbers and
// addresses aren't names, and shouldn't end up in commits.
func realName(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)), " ")
	letters, digits := 0, 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
		} else if unicode.IsDigit(r) {
			digits++
		}
	}
	if letters == 0 || digits > 4 || len([]rune(s)) > 40 || strings.ContainsAny(s, "@<>:/") {
		return ""
	}
	return s
}

func (p *people) namesPath() string { return filepath.Join(filepath.Dir(p.path), "names.yaml") }

// names are those people gave or the owner set, by handle. It needs p.mu.
func (p *people) names() (map[string]string, error) {
	out := map[string]string{}
	b, err := os.ReadFile(p.namesPath())
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", p.namesPath(), err)
	}
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}

// called is what to call someone, or "" if that isn't known.
func (p *people) called(handle string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := handleKey(handle)
	names, err := p.names()
	if err != nil {
		log.Printf("reading names: %v", err)
	}
	if n := realName(names[key]); n != "" {
		return n
	}
	approved, _ := p.load()
	return realName(approved[key])
}

var errNameTaken = errors.New("someone else goes by that name")

// setName remembers what to call someone. Only the owner can give them a name that is in
// use, or an agent could mistake them for that person.
func (p *people) setName(handle, name string, byOwner bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keepName(handle, name, byOwner)
}

// keepName is setName with p.mu held.
func (p *people) keepName(handle, name string, byOwner bool) error {
	key, name := handleKey(handle), realName(name)
	if key == "" || name == "" {
		return errors.New("that doesn't look like a name")
	}
	names, err := p.names()
	if err != nil {
		return err
	}
	approved, err := p.load()
	if err != nil {
		return err
	}
	for h, n := range approved {
		if !byOwner && h != key && names[h] == "" && strings.EqualFold(n, name) {
			return errNameTaken
		}
	}
	for h, n := range names {
		if !byOwner && h != key && strings.EqualFold(n, name) {
			return errNameTaken
		}
	}
	names[key] = name
	b, err := yaml.Marshal(names)
	if err != nil {
		return err
	}
	return writeFile(p.namesPath(), b)
}

// learnName takes the name out of an agent's answer and remembers it, if the
// sender really wrote it. It returns the answer, with a question if the name
// is taken.
func (d *dingo) learnName(sender, answer string, said []string) string {
	m := nameLine.FindStringSubmatch(answer)
	if m == nil {
		return answer
	}
	answer = strings.TrimSpace(nameLine.ReplaceAllString(answer, ""))
	name := realName(m[1])
	if name == "" || !strings.Contains(strings.ToLower(strings.Join(said, "\n")), strings.ToLower(name)) {
		return answer
	}
	switch err := d.people.setName(sender, name, false); {
	case errors.Is(err, errNameTaken):
		return strings.TrimSpace(answer + "\n\nI already know a " + name + ", so what else can I call you?")
	case err != nil:
		log.Printf("saving a name: %v", err)
	default:
		log.Printf("%s goes by %s", sender, name)
	}
	return answer
}
