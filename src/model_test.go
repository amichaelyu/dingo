package dingo

import (
	"context"
	"testing"

	"github.com/amichaelyu/dingo/src/agents"
)

func TestTheModelIsInTheSignature(t *testing.T) {
	r := talker(t)
	normal := r.work.Ask
	r.work.Ask = func(ctx context.Context, dir, prompt, resume string, o agents.Options) (string, string, error) {
		*o.Used = "claude-opus-5-6"
		return normal(ctx, dir, prompt, resume, o)
	}
	has(t, r.dm(owner, "hi"), "\n\n— Claude Opus 5.6")
}
