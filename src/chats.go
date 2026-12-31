package dingo

import (
	_ "embed"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/amichaelyu/dingo/src/connect"
	"github.com/amichaelyu/dingo/src/people"
	"github.com/amichaelyu/dingo/src/util"
	"github.com/amichaelyu/dingo/src/work"

	"gopkg.in/yaml.v3"
)

// Each chat has a folder of settings, chats/<name>/, outside ws/ so requests
// can't change them. They are read on every use, so edits apply right away:
//
//	AGENTS.md    extra instructions for the agent in this chat
//	access.yaml  the repos it may work on, and who may ask
//	memory.md    key details its agents noted down, see memory.go
//	people.yaml  who is in the chat, written by Dingo

// access is a chat's access.yaml. With repos in it, the chat works on those
// only, and its people may ask there even if they aren't approved elsewhere.
type access struct {
	Repos  map[string]work.Repo `yaml:"repos"`
	People []string             `yaml:"people"`
}

//go:embed guide.md
var guide string

// dir returns a chat's folder name, or "" if Dingo hasn't seen the chat.
func (d *dingo) dir(key string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.st.Chats[key]; c != nil {
		return c.Dir
	}
	return ""
}

func (d *dingo) access(dir string) (a access) {
	if dir == "" {
		return a
	}
	path := filepath.Join(d.work.Chats, dir, "access.yaml")
	b, err := os.ReadFile(path)
	if err == nil {
		err = yaml.Unmarshal(b, &a)
	}
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("ignoring %s: %v", path, err)
		}
		return access{}
	}
	repos := map[string]work.Repo{}
	for name, r := range a.Repos {
		if key := work.RepoKey(name); key != "" {
			repos[key] = r
		} else {
			log.Printf("%s: %q isn't an owner/name", path, name)
		}
	}
	a.Repos = repos
	for i, p := range a.People {
		a.People[i] = people.HandleKey(p)
	}
	return a
}

func (d *dingo) saveAccess(dir string, a access) error {
	path := filepath.Join(d.work.Chats, dir, "access.yaml")
	if len(a.Repos) == 0 {
		if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return saveYAML(path, a)
}

func saveYAML(path string, v any) error {
	b, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return util.WriteFile(path, b)
}

// member reports whether a chat's own list lets someone ask in it.
func (d *dingo) member(key, sender string) bool {
	a := d.access(d.dir(key))
	return sender != "" && len(a.Repos) > 0 && slices.Contains(a.People, sender)
}

func (d *dingo) instructions(dir string) string {
	b, err := os.ReadFile(filepath.Join(d.work.Chats, dir, "AGENTS.md"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("reading AGENTS.md: %v", err)
	}
	return strings.TrimSpace(string(b))
}

// meet records a group's name and people when they are new or have changed, so
// it can be given access before anyone in it asks for something.
func (d *dingo) meet(in connect.Room) {
	people := map[string]string{}
	for _, h := range in.Members {
		people[h], _ = d.people.Name(h)
	}
	d.enqueue(in.ID, func(c *work.Chat) {
		if err := d.place(c, in, ""); err != nil {
			log.Printf("chat folder: %v", err)
			return
		}
		path := filepath.Join(d.work.Chats, c.Dir, "people.yaml")
		before, _ := os.ReadFile(path)
		if after, err := yaml.Marshal(people); err == nil && string(after) == string(before) {
			return
		}
		if err := saveYAML(path, people); err != nil {
			log.Printf("recording who is in a chat: %v", err)
		}
	})
}

// removeMember takes someone out of every chat's own list and returns how many
// chats that was.
func (d *dingo) removeMember(handle string) (chats int) {
	files, _ := filepath.Glob(filepath.Join(d.work.Chats, "*", "access.yaml"))
	for _, f := range files {
		dir := filepath.Base(filepath.Dir(f))
		a := d.access(dir)
		if i := slices.Index(a.People, handle); i >= 0 {
			a.People = slices.DeleteFunc(a.People, func(p string) bool { return p == handle })
			if err := d.saveAccess(dir, a); err != nil {
				log.Printf("changing access: %v", err)
				continue
			}
			chats++
		}
	}
	return chats
}

// addGuide gives a chat with full access an AGENTS.md that explains how to run
// Dingo, for whichever agent works there. Claude Code only loads CLAUDE.md, so
// that one points to it. Each is written once, so both can be edited.
func (d *dingo) addGuide(c *work.Chat) {
	for name, text := range map[string]string{
		"AGENTS.md": strings.ReplaceAll(guide, "{root}", filepath.Dir(d.work.Ws)),
		"CLAUDE.md": "@AGENTS.md\n",
	} {
		path := filepath.Join(d.work.Root(c), name)
		if util.Exists(path) {
			continue
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			log.Printf("writing the guide: %v", err)
		}
	}
}
