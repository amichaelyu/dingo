package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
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
	Msg   message   `json:"msg"`
	At    time.Time `json:"at"`
	Runs  int       `json:"runs"`
	Reply string    `json:"reply"` // set once the work is done

	Threaded bool `json:"threaded,omitempty"` // the answer belongs in the message's thread
}

func (d *dingo) jobPath(j *job) string {
	return filepath.Join(d.data, "jobs", chatID(j.Msg.ID)+".json")
}

func (d *dingo) saveJob(j *job) {
	b, err := json.Marshal(j)
	if err == nil {
		if err = os.MkdirAll(filepath.Join(d.data, "jobs"), 0o700); err == nil {
			err = writeFile(d.jobPath(j), b)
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
	c       *chat
	queue   []func(*chat) // guarded by dingo.mu, like running
	running bool
	busy    bool // with a request, and not just a small chore; guarded by dingo.mu
}

func (d *dingo) lane(key string) *lane {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.lanes[key]
	if l == nil {
		l = &lane{c: &chat{ID: chatID(key)}}
		if saved := d.st.Chats[key]; saved != nil {
			l.c = saved.clone()
			l.c.upgrade()
		}
		d.lanes[key] = l
	}
	return l
}

func (d *dingo) enqueue(key string, f func(*chat)) {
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
func (d *dingo) publish(key string, c *chat) {
	d.mu.Lock()
	d.st.Chats[key] = c.clone()
	d.mu.Unlock()
	d.saveState()
}

// answer records a job's reply, then sends it.
func (d *dingo) answer(j *job, text string) {
	j.Reply = text
	d.saveJob(j)
	d.deliver(j)
}

func (d *dingo) deliver(j *job) {
	if d.trySend(j, false) == nil {
		d.dropJob(j)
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
				log.Printf("gave up on a reply after %s: %q", d.giveUp, j.Reply)
			} else if d.trySend(j, true) != nil {
				left = append(left, j)
				continue
			}
			d.dropJob(j)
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

// trySend sends a job's reply, repeating it for passing failures.
func (d *dingo) trySend(j *job, again bool) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("sending panicked")
			log.Printf("sending panicked: %v", r)
		}
	}()
	for try := 1; ; try++ {
		err := d.send(j, j.Reply, again)
		if err == nil {
			log.Printf("replied: %q", j.Reply)
			return nil
		}
		log.Printf("sending failed (try %d): %v", try, err)
		if try == 3 || errors.Is(err, errUnreachable) {
			return err
		}
		time.Sleep(time.Duration(try) * d.pause)
	}
}

// send sends one text, in the message's thread if it belongs there.
func (d *dingo) send(j *job, text string, again bool) error {
	var reply json.RawMessage
	if j.Threaded {
		reply = j.Msg.Reply
	}
	return d.client.Send(j.Msg.Chat, text, reply, again)
}

// tell sends a passing remark. If it doesn't go out, the answer still will.
func (d *dingo) tell(j *job, text string) {
	if err := d.send(j, text, false); err != nil {
		log.Printf("sending %q: %v", text, err)
		return
	}
	log.Printf("told them: %q", text)
}

// busy marks whether a chat's lane is working on a request.
func (d *dingo) busy(key string, on bool) {
	l := d.lane(key)
	d.mu.Lock()
	defer d.mu.Unlock()
	l.busy = on
}
