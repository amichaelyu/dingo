package dingo

import (
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	logLimit = 50 << 20 // trim the log past this
	logKeep  = 5 << 20  // to about this much
)

// size adds up the disk space of a file or folder; missing ones count as 0.
func size(path string) (total int64) {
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

// files lists everything a chat's session keeps on disk: its folder, its git
// history and its Claude conversation. All finished edits are on GitHub.
func (w *worker) files(c *chat) []string {
	paths := []string{filepath.Join(w.gitDirs, c.ID)}
	for _, dir := range []string{c.Dir, c.Next} {
		if dir == "" {
			continue
		}
		root := filepath.Join(w.ws, dir)
		paths = append(paths, root)
	}
	for _, t := range c.Talks {
		paths = append(paths, w.talkFiles(c, t)...)
	}
	return append(paths, filepath.Join(w.tmp, c.ID))
}

// tidy removes sessions unused for keep, then the least recently used ones
// until everything fits in limit bytes. Chats with a request running and
// chats with full access are left alone. A chat's name and
// settings stay: its next message starts a new session.
func (d *dingo) tidy(now time.Time) {
	trimLog(d.logPath)
	type entry struct {
		key  string
		c    *chat
		size int64
	}
	var all []entry
	// Claude conversations live outside Dingo's folder but count as its space.
	total := size(filepath.Dir(d.work.ws))
	d.mu.Lock()
	for key, c := range d.st.Chats {
		if c.Used.IsZero() { // from before this was recorded
			c = c.clone()
			c.Used = now
			d.st.Chats[key] = c
			if l := d.lanes[key]; l != nil && l.mu.TryLock() {
				l.c.Used = now
				l.mu.Unlock()
			}
		}
		if !c.Full {
			all = append(all, entry{key: key, c: c})
		}
	}
	d.mu.Unlock()
	for i := range all {
		for n, p := range d.work.files(all[i].c) {
			s := size(p)
			all[i].size += s
			if rel, err := filepath.Rel(d.work.projects, p); n > 0 && err == nil && filepath.IsLocal(rel) {
				total += s
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].c.Used.Before(all[j].c.Used) })
	for _, e := range all {
		old := now.Sub(e.c.Used) > d.keep
		if (e.size == 0 && len(e.c.Talks) == 0) || (!old && total <= d.limit) {
			continue
		}
		log.Printf("removing the session in ws/%s: %d MB, last used %s", e.c.Dir, e.size>>20, e.c.Used.Format(time.DateOnly))
		if d.forget(e.key) {
			total -= e.size
		}
	}
	if total > d.limit {
		log.Printf("still using %d MB of %d MB after removing old sessions", total>>20, d.limit>>20)
	}
	d.saveState()
}

// forget deletes a session's files.
func (d *dingo) forget(key string) bool {
	l := d.lane(key)
	if !l.mu.TryLock() {
		return false // in use after all
	}
	defer l.mu.Unlock()
	for _, p := range d.work.files(l.c) {
		if err := os.RemoveAll(p); err != nil {
			log.Printf("removing a session: %v", err)
			return false // its record stays, so this is tried again
		}
	}
	*l.c = chat{ID: l.c.ID, Title: l.c.Title, Dir: l.c.Dir, Used: l.c.Used, Choice: l.c.Choice, Ready: l.c.Ready, Landed: l.c.Landed}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.Chats[key] = l.c.clone()
	return true
}

// trimLog keeps the end of a log that has grown too long. launchd appends to
// it, so it is shortened in place.
func trimLog(path string) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= logLimit {
		return
	}
	tail := make([]byte, logKeep)
	if _, err := f.ReadAt(tail, info.Size()-logKeep); err != nil && err != io.EOF {
		return
	}
	if err := f.Truncate(0); err != nil {
		return
	}
	f.WriteAt(tail, 0)
}
