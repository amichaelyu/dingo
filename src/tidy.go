package dingo

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"dingo/src/work"
)

const (
	logLimit = 50 << 20 // trim the log past this
	logKeep  = 5 << 20  // to about this much
)

// tidy removes sessions unused for keep, then the least recently used ones
// until everything fits in limit bytes. Chats with a request running and
// chats with full access are left alone. A chat's name and
// settings stay: its next message starts a new session.
func (d *dingo) tidy(now time.Time) {
	trimLog(d.logPath)
	type entry struct {
		key  string
		c    *work.Chat
		size int64
	}
	var all []entry
	// Claude conversations live outside Dingo's folder but count as its space.
	total := work.Size(filepath.Dir(d.work.Ws))
	d.mu.Lock()
	for key, c := range d.st.Chats {
		if c.Used.IsZero() { // from before this was recorded
			c = c.Clone()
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
		for n, p := range d.work.Files(all[i].c) {
			s := work.Size(p)
			all[i].size += s
			if rel, err := filepath.Rel(d.work.Projects, p); n > 0 && err == nil && filepath.IsLocal(rel) {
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
	for _, p := range d.work.Files(l.c) {
		if err := os.RemoveAll(p); err != nil {
			log.Printf("removing a session: %v", err)
			return false // its record stays, so this is tried again
		}
	}
	*l.c = work.Chat{ID: l.c.ID, Title: l.c.Title, Dir: l.c.Dir, Used: l.c.Used, Choice: l.c.Choice, Signed: l.c.Signed, Account: l.c.Account, Accounts: l.c.Accounts, Ready: l.c.Ready, Landed: l.c.Landed}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.Chats[key] = l.c.Clone()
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
