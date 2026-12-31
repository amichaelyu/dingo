package dingo

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
)

// folderName turns a group or person's name into a safe folder name.
func folderName(name string) string {
	s := strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == ':':
			return '-'
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, name)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60])
	}
	// No hidden folders, and nothing that means "here" or "up".
	if s = strings.Trim(s, ". "); s == "" {
		return "chat"
	}
	return s
}

// claudeSlug is how Claude Code names a folder's directory in ~/.claude/projects.
func claudeSlug(path string) string {
	var b strings.Builder
	for _, u := range utf16.Encode([]rune(path)) {
		if u < 128 && (unicode.IsLetter(rune(u)) || unicode.IsDigit(rune(u))) {
			b.WriteByte(byte(u))
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// place gives a chat its folder in ws/ and moves the folder when the chat's
// name changes. save records progress, so a move cut short by a crash is
// finished the next time.
func (w *worker) place(c *chat, name string, taken map[string]bool, save func()) error {
	if c.Next != "" {
		if err := w.move(c, save); err != nil {
			return err
		}
	}
	title := folderName(name)
	if c.Dir != "" && c.Title == title {
		return os.MkdirAll(w.root(c), 0o755)
	}
	// Folder names are case-insensitive on a Mac. A settings folder left by
	// another chat is not reused, or a group could take its access by its name.
	dir := title
	for n := 2; !strings.EqualFold(dir, c.Dir) && (taken[strings.ToLower(dir)] || exists(filepath.Join(w.ws, dir)) || exists(filepath.Join(w.chats, dir))); n++ {
		dir = fmt.Sprintf("%s %d", title, n)
	}
	c.Title = title
	if c.Dir == "" {
		c.Dir = dir
		save()
		return os.MkdirAll(w.root(c), 0o755)
	}
	if dir == c.Dir {
		save()
		return nil
	}
	c.Next = dir
	save()
	return w.move(c, save)
}

// move finishes c.Dir -> c.Next. Every step can be repeated.
func (w *worker) move(c *chat, save func()) error {
	from, to := filepath.Join(w.ws, c.Dir), filepath.Join(w.ws, c.Next)
	if err := os.Rename(from, to); err != nil && !(errors.Is(err, fs.ErrNotExist) && exists(to)) {
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("renaming the chat folder: %w", err)
		}
		if err := os.MkdirAll(to, 0o755); err != nil {
			return err
		}
	}
	settings := filepath.Join(w.chats, c.Dir)
	if err := os.Rename(settings, filepath.Join(w.chats, c.Next)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("renaming the chat's settings: %w", err)
	}
	// Claude Code files conversations by folder. Only this chat's are moved:
	// two folder names can share one slug.
	for _, t := range c.Talks {
		if t.Agent != "claude" || t.ID == "" {
			continue // the others don't file by folder
		}
		id := t.ID
		old, next := filepath.Join(w.projectsOf(c), claudeSlug(from)), filepath.Join(w.projectsOf(c), claudeSlug(to))
		if old == next {
			continue
		}
		if err := os.MkdirAll(next, 0o700); err != nil {
			return err
		}
		for _, f := range []string{id + ".jsonl", id} {
			if err := os.Rename(filepath.Join(old, f), filepath.Join(next, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("moving the Claude conversation: %w", err)
			}
		}
		os.Remove(old) // only succeeds once empty
	}
	c.Dir, c.Next = c.Next, ""
	save()
	return nil
}
