package dingo

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
)

// waiting is the branch of a repo's latest change that isn't merged yet.
func (c *chat) waiting(name string) string {
	if b := c.Ready[name]; b != "" {
		return b
	}
	return c.Heads[name]
}

// mergeNote tells the agent what there is to merge.
func (c *chat) mergeNote() string {
	var list []string
	for _, name := range slices.Sorted(maps.Keys(c.repos)) {
		if b := c.waiting(name); b != "" {
			list = append(list, name)
		}
	}
	if len(list) == 0 {
		return ""
	}
	return "(With a preview, not merged yet: " + strings.Join(list, ", ") + ")\n\n"
}

// merge puts a repo's waiting change on its main branch. It returns a line for
// the reply, and whether it is there now.
func (w *worker) merge(ctx context.Context, c *chat, name string) (note string, ok bool, err error) {
	branch, base := c.waiting(name), c.repos[name].Base
	if branch == "" {
		return "There's no change waiting to be merged.", false, nil
	}
	for try := 1; ; try++ {
		if _, err := w.git(ctx, c, name, "fetch", "-q", "--prune", "--no-recurse-submodules", "origin"); err != nil {
			return "", false, err
		}
		if _, err := w.git(ctx, c, name, "rev-parse", "-q", "--verify", "origin/"+branch); err != nil {
			delete(c.Ready, name)
			delete(c.Heads, name)
			return "That change's branch is gone from GitHub, so it was merged or deleted already.", false, nil
		}
		if ahead, err := w.git(ctx, c, name, "cherry", "origin/"+base, "origin/"+branch); err == nil && !strings.Contains(ahead, "+ ") {
			delete(c.Ready, name)
			delete(c.Heads, name)
			return "That's on " + base + " already.", false, nil
		}
		if _, err := w.git(ctx, c, name, "checkout", "-q", "-f", "--detach", "origin/"+base); err != nil {
			return "", false, err
		}
		if _, err := w.git(ctx, c, name, "merge", "-q", "--no-ff", "--no-verify", w.sign(ctx), "-m", c.credit("Merge "+branch), "origin/"+branch); err != nil {
			log.Printf("merging: %v", err)
			w.git(ctx, c, name, "merge", "--abort")
			delete(c.Heads, name) // the next request starts from the live version
			return fmt.Sprintf("I couldn't merge that: it clashes with newer changes on %s. Ask me to redo it on the current version.", base), false, nil
		}
		_, err := w.git(ctx, c, name, "push", "-q", "--no-verify", "--recurse-submodules=no", "origin", "HEAD:refs/heads/"+base)
		if err == nil {
			break
		}
		if try == 2 { // once more, in case someone pushed just now
			log.Printf("merging: %v", err)
			return fmt.Sprintf("GitHub didn't let me merge into %s of %s, so someone needs to do that there: https://github.com/%s/compare/%s...%s", base, name, name, base, branch), false, nil
		}
	}
	commit, err := w.git(ctx, c, name, "rev-parse", "HEAD")
	if err != nil {
		return "", false, err
	}
	if c.Landed == nil {
		c.Landed = map[string][]landed{}
	}
	c.Landed[name] = append(c.Landed[name], landed{commit, branch})
	delete(c.Ready, name)
	delete(c.Heads, name)
	log.Printf("merged %s of %s into %s", branch, name, base)
	return fmt.Sprintf("✅ Merged into %s.", base), true, nil
}
