package people

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/amichaelyu/dingo/src/util"

	"gopkg.in/yaml.v3"
)

// RealName tidies a name, or returns "" if it can't be one. Numbers and
// addresses aren't names, and shouldn't end up in commits.
func RealName(s string) string {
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

func (p *People) namesPath() string { return filepath.Join(filepath.Dir(p.Path), "names.yaml") }

// names are those people gave or the owner set, by handle. It needs p.mu.
func (p *People) names() (map[string]string, error) {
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

// Called is what to call someone, or "" if that isn't known.
func (p *People) Called(handle string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := HandleKey(handle)
	names, err := p.names()
	if err != nil {
		log.Printf("reading names: %v", err)
	}
	if n := RealName(names[key]); n != "" {
		return n
	}
	approved, _ := p.load()
	return RealName(approved[key])
}

var ErrNameTaken = errors.New("someone else goes by that name")

// SetName remembers what to call someone. Only the owner can give them a name that is in
// use, or an agent could mistake them for that person.
func (p *People) SetName(handle, name string, byOwner bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keepName(handle, name, byOwner)
}

// keepName is setName with p.mu held.
func (p *People) keepName(handle, name string, byOwner bool) error {
	key, name := HandleKey(handle), RealName(name)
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
			return ErrNameTaken
		}
	}
	for h, n := range names {
		if !byOwner && h != key && strings.EqualFold(n, name) {
			return ErrNameTaken
		}
	}
	names[key] = name
	b, err := yaml.Marshal(names)
	if err != nil {
		return err
	}
	return util.WriteFile(p.namesPath(), b)
}
