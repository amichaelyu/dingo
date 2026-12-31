package dingo

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/amichaelyu/dingo/src/agents"
)

func TestStop(t *testing.T) {
	r := newRig(t)
	has(t, r.dm(owner, "stop"), "not working on anything")
	working := make(chan bool)
	r.work.Ask = func(ctx context.Context, _, _, _ string, _ agents.Options) (string, string, error) {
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
