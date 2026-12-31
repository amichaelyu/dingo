// Package people keeps who may use Dingo, and what to call them.
package people

import (
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/amichaelyu/dingo/src/util"

	"gopkg.in/yaml.v3"
)

// People is the approval list: handle (+15551234567 or an email) -> name.
// It is re-read on every use, so edits apply without a restart.
type People struct {
	Path    string
	mu      sync.Mutex
	Contact func(name, handle string) (bool, error) // nil if the platform has no address book
	Later   func(func())                            // runs something on its own
	adding  sync.Mutex                              // held while adding contacts
}

var nonDigits = regexp.MustCompile(`\D`)

var platformID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*:[^\s:]+$`)

// HandleKey normalizes a handle: lowercase email, or +<country><number>, or a
// platform's own kind of id, written like "slack:U123". Ten-digit numbers are
// taken as US numbers. Returns "" if it is none of these.
func HandleKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "mailto:"), "tel:")
	if strings.Contains(s, "@") {
		return s
	}
	digits := nonDigits.ReplaceAllString(s, "")
	switch {
	case strings.HasPrefix(s, "+") && len(digits) >= 8:
		return "+" + digits
	case len(digits) == 10:
		return "+1" + digits
	case len(digits) == 11 && digits[0] == '1':
		return "+" + digits
	}
	if raw = strings.TrimSpace(raw); platformID.MatchString(raw) {
		return raw
	}
	return ""
}

func (p *People) load() (map[string]string, error) {
	raw := map[string]string{}
	b, err := os.ReadFile(p.Path)
	if errors.Is(err, os.ErrNotExist) {
		return raw, nil
	} else if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", p.Path, err)
	}
	out := make(map[string]string, len(raw))
	for h, name := range raw {
		if k := HandleKey(h); k != "" {
			out[k] = name
		}
	}
	return out, nil
}

func (p *People) save(m map[string]string) error {
	b, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	return util.WriteFile(p.Path, b)
}

func (p *People) Name(handle string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, err := p.load()
	if err != nil {
		return "", false
	}
	name, ok := m[HandleKey(handle)]
	return name, ok
}

// Allow approves someone and adds them to the platform's contacts.
func (p *People) Allow(handle, name string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key, name := HandleKey(handle), strings.TrimSpace(name)
	if key == "" || name == "" {
		return "", fmt.Errorf("need a number like +15551234567 (or an email) and a name")
	}
	m, err := p.load()
	if err != nil {
		return "", err
	}
	m[key] = name
	if err := p.save(m); err != nil {
		return "", err
	}
	if RealName(name) != "" {
		if err := p.keepName(key, name, true); err != nil {
			return "", err
		}
	}
	p.AddContacts([]string{key})
	return name + " is approved.", nil
}

// AllowAll approves everyone in a group and adds them to its contacts. Their
// names aren't known, so anyone new goes by their number until `allow` names them.
func (p *People) AllowAll(handles []string) string {
	p.mu.Lock()
	m, err := p.load()
	if err != nil {
		p.mu.Unlock()
		return "Crikey, that didn't work: " + err.Error()
	}
	sort.Strings(handles)
	fresh := 0
	for _, h := range handles {
		if _, ok := m[h]; !ok {
			m[h] = h
			fresh++
		}
	}
	err = p.save(m)
	p.mu.Unlock()
	if err != nil {
		return "Crikey, that didn't work: " + err.Error()
	}
	p.AddContacts(handles)
	return fmt.Sprintf("Too easy. 🐾 Everyone here can ask me for things now (%d new).", fresh)
}

// AddContacts adds people to Contacts, by name where one is known. That can take
// long or get stuck on a permission prompt, so nothing waits for it.
func (p *People) AddContacts(handles []string) {
	if p.Contact == nil {
		return
	}
	handles = slices.Clone(handles)
	p.Later(func() {
		p.adding.Lock()
		defer p.adding.Unlock()
		for _, h := range handles {
			name, ok := p.Name(h)
			if !ok {
				name = h
			}
			if _, err := p.Contact(name, h); err != nil {
				log.Printf("adding people to Contacts failed at %s, not trying the rest: %v", h, err)
				return
			}
		}
	})
}

func (p *People) Remove(handle string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, err := p.load()
	if err != nil {
		return err
	}
	key := HandleKey(handle)
	if _, ok := m[key]; !ok {
		return fmt.Errorf("%s isn't approved", handle)
	}
	delete(m, key)
	return p.save(m)
}

func (p *People) List() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, err := p.load()
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(m))
	names, err := p.names()
	if err != nil {
		return "", err
	}
	for h, name := range m {
		if n := names[h]; n != "" {
			name = n
		}
		lines = append(lines, name+" "+h)
	}
	sort.Strings(lines)
	if len(lines) == 0 {
		return "Nobody is approved.", nil
	}
	return strings.Join(lines, "\n"), nil
}
