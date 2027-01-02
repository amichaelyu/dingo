package dingo

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dingo/src/connect"
	"dingo/src/texts"
	"dingo/src/util"
	"dingo/src/work"
)

const (
	// An unanswered message is kept, and its reply retried, for this long.
	answerWithin = 24 * time.Hour
	// A request that is cut off this many times is given up on, so one that
	// crashes Dingo can't do so forever.
	maxRuns = 3
	// Requests from different chats that may run at the same time.
	maxParallel = 4
)

// job is a message that still needs its reply delivered. Each is a file in
// data/jobs until then, so a restart picks it up again.
type job struct {
	Msg   connect.Message `json:"msg"`
	At    time.Time       `json:"at"`
	Runs  int             `json:"runs"`
	Reply string          `json:"reply"` // set once the work is done

	Adds  bool            `json:"adds,omitempty"`  // see addsOn
	Talk  string          `json:"talk,omitempty"`  // the session it is for
	By    string          `json:"by,omitempty"`    // the agent whose answer it is
	Under json.RawMessage `json:"under,omitempty"` // the thread to answer in, as the connector gave it

	To   map[int]json.RawMessage `json:"to,omitempty"`   // messages that parts of the reply are for
	Sent int                     `json:"sent,omitempty"` // parts of the reply that went out

	Previews []work.Preview `json:"previews,omitempty"` // still to be added to the reply, see addPreviews
	Last     string         `json:"last,omitempty"`     // id of the last text that went out

	Timer int    `json:"timer,omitempty"` // the number of the task it is, see reminders.go
	Late  string `json:"late,omitempty"`  // says so, if that is late

	Plain bool `json:"plain,omitempty"` // the reply goes out as it is, see mail.go

	Failed bool      `json:"failed,omitempty"` // the reply says that it didn't work
	marked chan bool // closed once the last reaction is on the message
	asking
}

func (d *dingo) jobPath(j *job) string {
	return filepath.Join(d.data, "jobs", util.Hash(j.Msg.ID)+".json")
}

func (d *dingo) saveJob(j *job) {
	b, err := json.Marshal(j)
	if err == nil {
		if err = os.MkdirAll(filepath.Join(d.data, "jobs"), 0o700); err == nil {
			err = util.WriteFile(d.jobPath(j), b)
		}
	}
	if err != nil {
		log.Printf("saving a message failed: %v", err)
	}
}

func (d *dingo) dropJob(j *job) {
	if err := os.Remove(d.jobPath(j)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("removing a finished message: %v", err)
	}
}

// resume picks up the messages that were unanswered when Dingo last stopped.
func (d *dingo) resume() {
	paths, _ := filepath.Glob(filepath.Join(d.data, "jobs", "*.json"))
	var jobs []*job
	for _, p := range paths {
		b, err := os.ReadFile(p)
		j := &job{}
		if err == nil {
			err = json.Unmarshal(b, j)
		}
		if err == nil && j.Msg.ID == "" {
			err = errors.New("it has no id")
		}
		if err != nil {
			log.Printf("unreadable message %s: %v", p, err)
			continue
		}
		jobs = append(jobs, j)
	}
	sort.Slice(jobs, func(a, b int) bool { return jobs[a].At.Before(jobs[b].At) })
	for _, j := range jobs {
		switch {
		case time.Since(j.At) > d.giveUp:
			log.Printf("no answer possible within %s, dropping a message", d.giveUp)
			d.dropJob(j)
		case j.Reply != "":
			d.spawn(func() { d.deliver(j) })
		case j.Timer != 0:
			d.runTask(j)
		case !d.accept(j, false):
			d.dropJob(j)
		}
	}
}

// spawn runs f on its own, surviving a panic in it.
func (d *dingo) spawn(f func()) {
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer caught()
		f()
	}()
}

func caught() {
	if r := recover(); r != nil {
		log.Printf("handling a message panicked: %v", r)
	}
}

// lane runs one chat's requests in order. Different chats run in parallel.
type lane struct {
	mu      sync.Mutex // held while a request runs; guards c
	c       *work.Chat
	queue   []func(*work.Chat) // guarded by dingo.mu, like running
	running bool
	busy    bool               // with a request, and not just a small chore; guarded by dingo.mu, like the rest
	now     *job               // the request it is busy with
	pending []*job             // requests that haven't started
	cancel  context.CancelFunc // stops the running request, if there is one
	epoch   int                // goes up with each command that messages aren't combined across
}

func (d *dingo) lane(key string) *lane {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.lanes[key]
	if l == nil {
		l = &lane{c: &work.Chat{ID: util.Hash(key)}}
		if saved := d.st.Chats[key]; saved != nil {
			l.c = saved.Clone()
			l.c.Upgrade()
		}
		d.lanes[key] = l
	}
	return l
}

func (d *dingo) enqueue(key string, f func(*work.Chat)) {
	l := d.lane(key)
	d.wg.Add(1)
	d.mu.Lock()
	defer d.mu.Unlock()
	l.queue = append(l.queue, f)
	if !l.running {
		l.running = true
		go d.drain(l)
	}
}

func (d *dingo) drain(l *lane) {
	for {
		d.mu.Lock()
		if len(l.queue) == 0 {
			l.running = false
			d.mu.Unlock()
			return
		}
		f := l.queue[0]
		l.queue = l.queue[1:]
		d.mu.Unlock()
		func() {
			defer d.wg.Done()
			defer caught()
			l.mu.Lock()
			defer l.mu.Unlock()
			f(l.c)
		}()
	}
}

// publish saves a chat's state. Others only ever see the saved copy.
func (d *dingo) publish(key string, c *work.Chat) {
	d.mu.Lock()
	d.st.Chats[key] = c.Clone()
	d.mu.Unlock()
	d.saveState()
}

// answer records a job's reply, then sends it.
func (d *dingo) answer(j *job, text string) {
	d.settle(j, text)
	d.deliver(j)
}

// settle records a job's reply. From here on a restart sends that, so the
// messages it took in needn't be kept.
func (d *dingo) settle(j *job, text string) {
	j.Reply = text
	d.saveJob(j)
	for _, w := range j.with {
		d.dropJob(w)
	}
}

// fail answers that it didn't work.
func (d *dingo) fail(j *job, text string) {
	j.Failed = true
	d.answer(j, j.about()+text)
}

func (d *dingo) deliver(j *job) {
	if d.trySend(j, false) == nil {
		d.sent(j)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.unsent = append(d.unsent, j)
	if !d.retrying {
		d.retrying = true
		go d.retry()
	}
}

// retry resends failed replies until they go out or are too old. All replies
// share one schedule, because platforms limit those who ask too often.
func (d *dingo) retry() {
	for i := 0; ; i++ {
		time.Sleep(d.waits[min(i, len(d.waits)-1)])
		d.mu.Lock()
		jobs := d.unsent
		d.unsent = nil
		d.mu.Unlock()
		var left []*job
		for _, j := range jobs {
			if time.Since(j.At) > d.giveUp {
				log.Printf("gave up on a reply after %s: %q", d.giveUp, j.logged(j.Reply))
				d.dropJob(j)
			} else if d.trySend(j, true) != nil {
				left = append(left, j)
			} else {
				d.sent(j)
			}
		}
		d.mu.Lock()
		d.unsent = append(left, d.unsent...)
		done := len(d.unsent) == 0
		if done {
			d.retrying = false
		}
		d.mu.Unlock()
		if done {
			return
		}
	}
}

// sent follows up on a reply that went out.
func (d *dingo) sent(j *job) {
	if len(j.Previews) == 0 {
		d.finish(j)
		return
	}
	d.spawn(func() { d.addPreviews(j) })
}

// iMessage takes edits for 15 minutes.
const editable = 14 * time.Minute

// building stands in a reply where addPreviews puts how it went.
func building(previews []work.Preview) string {
	live := 0
	for _, p := range previews {
		if p.Live {
			live++
		}
	}
	switch live {
	case 0:
		return "🐾 The preview is building."
	case len(previews):
		return "🐾 The live site is building."
	}
	return "🐾 The live site and the preview are building."
}

// addPreviews waits for a reply's previews and puts them in it, or in a text of their own if it
// can't be edited.
func (d *dingo) addPreviews(j *job) {
	var lines []string
	for _, p := range j.Previews {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
		shows := d.work.Shows(ctx, p)
		if p.Live && shows {
			lines = append(lines, "✅ The live site is up to date.")
		} else if p.Live {
			lines = append(lines, "I can't tell if the live site has it yet. Have a look in a few minutes.")
		} else if shows {
			lines = append(lines, "🐾 Preview: "+p.URL)
		} else if p.Updates() {
			lines = append(lines, "I can't tell if the new version is up yet, so the preview may still show the one before: "+p.URL)
		} else {
			lines = append(lines, "The preview isn't up yet, so the build may have failed. It would be here: "+p.URL)
		}
		cancel()
	}
	found := strings.Join(lines, "\n\n")
	parts := texts.SplitAnswer(j.Reply)
	if d.client.Edits() && j.Last != "" && time.Since(j.At) < editable {
		text := j.sign(strings.Replace(parts[len(parts)-1].Text, building(j.Previews), found, 1))
		plain, markup := texts.Render(text)
		err := d.client.Edit(j.Last, connect.Outgoing{To: j.Msg.Chat, Text: plain, HTML: markup})
		if err == nil {
			log.Printf("edited the reply: %q", found)
			d.finish(j)
			return
		}
		log.Printf("editing a reply: %v", err)
	}
	j.Previews, j.By, j.Sent, j.To, j.At = nil, "", 0, nil, time.Now()
	d.answer(j, found)
}

// sign says whose answer it is, at the end of the last text.
func (j *job) sign(text string) string {
	if j.By == "" {
		return text
	}
	return text + "\n\n*— " + j.By + "*"
}

// trySend sends a job's reply, repeating it for passing failures.
func (d *dingo) trySend(j *job, again bool) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("sending panicked")
			log.Printf("sending panicked: %v", r)
		}
	}()
	parts := texts.SplitAnswer(j.Reply)
	if j.Plain {
		parts = []texts.TextPart{{Text: j.Reply}}
	}
	for try := 1; j.Sent < len(parts); try++ {
		part := parts[j.Sent]
		if j.Sent == len(parts)-1 {
			part.Text = j.sign(part.Text)
		}
		id, err := d.send(j, part, again)
		if err == nil {
			log.Printf("replied: %q", j.logged(part.Text))
			j.Last = id
			if j.Sent++; j.Sent < len(parts) || len(j.Previews) > 0 {
				d.saveJob(j) // so a restart doesn't repeat it
			}
			try = 0
			continue
		}
		log.Printf("sending failed (try %d): %v", try, err)
		if try == 3 || errors.Is(err, connect.ErrUnreachable) {
			return err
		}
		time.Sleep(time.Duration(try) * d.pause)
	}
	return nil
}

// logged is what the log says of a reply. What mail says stays out of it, as agents
// with full access read the log.
func (j *job) logged(text string) string {
	if j.Plain {
		return "(about mail)"
	}
	return text
}

// send sends one text. Replying to it then leads to its session.
func (d *dingo) send(j *job, part texts.TextPart, again bool) (id string, err error) {
	plain, markup := part.Text, ""
	if !j.Plain {
		plain, markup = texts.Render(part.Text)
	}
	under := j.Under
	if to := j.To[part.To]; to != nil {
		under = to
	}
	id, err = d.client.Send(connect.Outgoing{To: j.Msg.Chat, Text: plain, HTML: markup, Reply: under, Again: again})
	if err == nil && id != "" && j.Talk != "" {
		key := j.Msg.Chat.ID
		d.enqueue(key, func(c *work.Chat) {
			if c.Talks[j.Talk] != nil {
				c.Threads[id] = j.Talk
				d.publish(key, c)
			}
		})
	}
	return id, err
}

// tell sends a passing remark. If it doesn't go out, the answer still will.
func (d *dingo) tell(j *job, text string) {
	if _, err := d.send(j, texts.TextPart{Text: text}, false); err != nil {
		log.Printf("sending %q: %v", text, err)
		return
	}
	log.Printf("told them: %q", text)
}

// tellLater does so if the work isn't done soon. Stop it before answering.
func (d *dingo) tellLater(j *job, text string) (stop func()) {
	done, ended := make(chan bool), make(chan bool)
	go func() {
		defer close(ended)
		select {
		case <-done:
		case <-time.After(d.quiet):
			d.tell(j, text)
		}
	}()
	return func() { close(done); <-ended }
}

const (
	markSeen   = "🐾"
	markDone   = "✅"
	markFailed = "⚠️"
)

// mark reacts to a job's message, which replaces the reaction before. It
// doesn't hold anything up, but keeps their order.
func (d *dingo) mark(j *job, emoji string) {
	if !d.client.Reactions() || j.Msg.Self == nil {
		return
	}
	before, done := j.marked, make(chan bool)
	j.marked = done
	d.spawn(func() {
		defer close(done)
		if before != nil {
			<-before
		}
		if err := d.client.React(j.Msg.Chat, j.Msg.Self, emoji); err != nil {
			log.Printf("reacting with %s: %v", emoji, err)
		}
	})
}

// finish is for a job whose reply went out.
func (d *dingo) finish(j *job) {
	d.dropJob(j)
	mark := markDone
	if j.Failed {
		mark = markFailed
	}
	d.mark(j, mark)
	for _, m := range j.with { // only the first of a chain has a reaction, see follows
		if m.marked != nil {
			d.mark(m, mark)
		}
	}
}
