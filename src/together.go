package dingo

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"dingo/src/agents"
	"dingo/src/connect"
	"dingo/src/people"
	"dingo/src/work"
)

// People often finish a thought in the next text. Those that quickly follow one
// another are one request: Dingo waits a moment for more before it starts, and
// if more comes while it works, it holds its answer and gives one for all.

const (
	settleFor  = 2500 * time.Millisecond // how long to wait for more, after each text
	maxSettles = 4                       // of those waits, so it does start
	sameGo     = 2 * time.Minute         // texts further apart than this stand alone
	noTag      = 20 * time.Second        // and in a group, those without a tag
	maxRounds  = 3                       // of holding an answer, so it does go out
)

// asking is what accept found out about a request, for request.
type asking struct {
	named *agents.Agent // the agent it names, if any
	name  string        // who sent it
	text  string
	full  bool
	epoch int    // see lane.epoch
	taken bool   // part of an earlier request now; guarded by dingo.mu
	with  []*job // the messages this request took in
}

// wait queues a request behind the others in its chat.
func (d *dingo) wait(l *lane, j *job) (busy bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	j.epoch = l.epoch
	l.pending = append(l.pending, j)
	return l.busy
}

// start takes a request off the queue. It returns false if an earlier one has
// taken it in.
func (d *dingo) start(l *lane, j *job) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	l.pending = slices.DeleteFunc(l.pending, func(p *job) bool { return p == j })
	l.busy = !j.taken
	if l.busy {
		l.now = j
		if j.marked == nil { // it looked like part of an earlier request, but wasn't taken in
			d.mark(j, markSeen)
		}
	}
	return l.busy
}

// follows reports whether a text seems to carry on from one that Dingo hasn't
// answered yet, as takeIn will find out. Only the first of a chain gets a reaction.
func (d *dingo) follows(key string, msg connect.Message) bool {
	l := d.lane(key)
	d.mu.Lock()
	defer d.mu.Unlock()
	jobs := slices.Clone(l.pending)
	if l.busy && l.now != nil {
		jobs = append(append(jobs, l.now), l.now.with...)
	}
	return slices.ContainsFunc(jobs, func(j *job) bool {
		return j.Timer == 0 && j.epoch == l.epoch && people.HandleKey(j.Msg.Sender) == people.HandleKey(msg.Sender) &&
			(!msg.InThread || j.Msg.Thread == msg.Thread) && time.Duration(msg.Sent-j.Msg.Sent)*time.Millisecond < d.together
	})
}

// addsOn reports whether a text in a group without a tag carries on from what its
// sender just asked: Dingo hasn't answered yet, and it came right after.
func (d *dingo) addsOn(key string, msg connect.Message) bool {
	if msg.InThread {
		return false
	}
	l := d.lane(key)
	d.mu.Lock()
	defer d.mu.Unlock()
	jobs := slices.Clone(l.pending)
	if l.busy && l.now != nil {
		jobs = append(append(jobs, l.now), l.now.with...)
	}
	return slices.ContainsFunc(jobs, func(j *job) bool {
		gap := time.Duration(msg.Sent-j.Msg.Sent) * time.Millisecond
		return people.HandleKey(j.Msg.Sender) == people.HandleKey(msg.Sender) && gap >= 0 && gap < noTag
	})
}

func (d *dingo) stop(l *lane) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l.busy, l.now = false, nil
}

// cut keeps messages before and after a command like "new" apart.
func (d *dingo) cut(key string) {
	l := d.lane(key)
	d.mu.Lock()
	defer d.mu.Unlock()
	l.epoch++
}

// takeIn returns the waiting messages that carry on from a request's last one,
// and makes them part of it.
func (d *dingo) takeIn(l *lane, c *work.Chat, j *job) (more []*job) {
	if j.Timer != 0 {
		return nil // nobody wrote it, so nobody adds to it
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	last := j.Msg.Sent
	if n := len(j.with); n > 0 {
		last = j.with[n-1].Msg.Sent
	}
	for _, p := range l.pending {
		m := p.Msg
		if p.Timer != 0 || p.named != nil || p.epoch != j.epoch || people.HandleKey(m.Sender) != people.HandleKey(j.Msg.Sender) || (p.Talk != "" && p.Talk != j.Talk) ||
			(m.InThread && c.Threads[m.Thread] != j.Talk) || time.Duration(m.Sent-last)*time.Millisecond >= d.together {
			continue
		}
		p.taken, last = true, m.Sent
		more = append(more, p)
		c.Threads[m.ID] = j.Talk
		if m.Thread != "" {
			c.Threads[m.Thread] = j.Talk
		}
	}
	l.pending = slices.DeleteFunc(l.pending, func(p *job) bool { return p.taken })
	j.with = append(j.with, more...)
	return more
}

// prompt puts messages to an agent. Call cleanup when it is done with them.
func (d *dingo) prompt(c *work.Chat, t *work.Talk, jobs []*job) (prompt string, cleanup func()) {
	var texts, files []string
	var cleanups []func()
	for _, j := range jobs {
		texts = append(texts, fmt.Sprintf("Message %d from %s:\n\n%s", t.Hear(j.Msg), j.name, j.text))
		paths, done := d.attachments(c, j.Msg)
		files, cleanups = append(files, paths...), append(cleanups, done)
	}
	prompt = strings.Join(texts, "\n\n")
	if len(files) > 0 {
		prompt += "\n\nAttached files (read them; they are not part of any project):\n" + strings.Join(files, "\n")
	}
	return prompt, func() {
		for _, f := range cleanups {
			f()
		}
	}
}
