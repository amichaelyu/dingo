package dingo

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestStop(t *testing.T) {
	r := newRig(t)
	has(t, r.dm(owner, "stop"), "not working on anything")
	working := make(chan bool)
	r.work.ask = func(ctx context.Context, _, _, _ string, _ options) (string, string, error) {
		if _, limited := ctx.Deadline(); limited {
			t.Error("the request has a time limit")
		}
		close(working)
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}
		return "", "", ctx.Err()
	}
	long, stop := r.msg(owner, "take forever"), r.msg(owner, "stop")
	r.handle(incoming{msg: &long})
	<-working
	r.handle(incoming{msg: &stop})
	r.wg.Wait()
	has(t, strings.Join(r.sent(), "\n"), "Stopped.")
}
