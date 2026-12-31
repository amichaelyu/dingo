package work

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/amichaelyu/dingo/src/util"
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

// ClaudeSlug is how Claude Code names a folder's directory in ~/.claude/projects.
func ClaudeSlug(path string) string {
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

// Place gives a chat its folder in ws/ and moves the folder when the chat's
// name changes. save records progress, so a move cut short by a crash is
// finished the next time.
func (w *Worker) Place(c *Chat, name string, taken map[string]bool, save func()) error {
	if c.Next != "" {
		if err := w.move(c, save); err != nil {
			return err
		}
	}
	title := folderName(name)
	if c.Dir != "" && c.Title == title {
		return os.MkdirAll(w.Root(c), 0o755)
	}
	// Folder names are case-insensitive on a Mac. A settings folder left by
	// another chat is not reused, or a group could take its access by its name.
	dir := title
	for n := 2; !strings.EqualFold(dir, c.Dir) && (taken[strings.ToLower(dir)] || util.Exists(filepath.Join(w.Ws, dir)) || util.Exists(filepath.Join(w.Chats, dir))); n++ {
		dir = fmt.Sprintf("%s %d", title, n)
	}
	c.Title = title
	if c.Dir == "" {
		c.Dir = dir
		save()
		return os.MkdirAll(w.Root(c), 0o755)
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
func (w *Worker) move(c *Chat, save func()) error {
	from, to := filepath.Join(w.Ws, c.Dir), filepath.Join(w.Ws, c.Next)
	if err := os.Rename(from, to); err != nil && !(errors.Is(err, fs.ErrNotExist) && util.Exists(to)) {
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("renaming the chat folder: %w", err)
		}
		if err := os.MkdirAll(to, 0o755); err != nil {
			return err
		}
	}
	settings := filepath.Join(w.Chats, c.Dir)
	if err := os.Rename(settings, filepath.Join(w.Chats, c.Next)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("renaming the chat's settings: %w", err)
	}
	// Claude Code files conversations by folder. Only this chat's are moved:
	// two folder names can share one slug.
	for _, t := range c.Talks {
		if t.Agent != "claude" || t.ID == "" {
			continue // the others don't file by folder
		}
		id := t.ID
		old, next := filepath.Join(w.projectsOf(c), ClaudeSlug(from)), filepath.Join(w.projectsOf(c), ClaudeSlug(to))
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

// Size adds up the disk space of a file or folder; missing ones count as 0.
func Size(path string) (total int64) {
	filepath.WalkDir(path, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// Files lists everything a chat's session keeps on disk: its folder, its git
// history and its Claude conversation. All finished edits are on GitHub.
func (w *Worker) Files(c *Chat) []string {
	paths := []string{filepath.Join(w.GitDirs, c.ID)}
	for _, dir := range []string{c.Dir, c.Next} {
		if dir == "" {
			continue
		}
		root := filepath.Join(w.Ws, dir)
		paths = append(paths, root)
	}
	for _, t := range c.Talks {
		paths = append(paths, w.talkFiles(c, t)...)
	}
	return append(paths, filepath.Join(w.Tmp, c.ID))
}
