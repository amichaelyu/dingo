package agents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexWithAndWithoutRestrictions(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		dir, home := t.TempDir(), t.TempDir()
		write(t, filepath.Join(home, "auth.json"), "{}")
		refuse := ""
		if restricted {
			refuse = `case "$*" in *danger-full-access*) echo '{"type":"item.completed","item":{"id":"0","type":"error","message":"Configured value for ` + "`permission_profile`" + ` is disallowed by requirements; falling back"}}'; sleep 5; touch ` + dir + `/went-on;; esac`
		}
		write(t, filepath.Join(dir, "codex"), "#!/bin/bash\necho \"$*\" >> "+dir+"/runs\n"+refuse+`
echo '{"type":"thread.started","thread_id":"a"}'
echo '{"type":"item.completed","item":{"id":"1","type":"agent_message","text":"Done."}}'
echo '{"type":"turn.completed"}'
`)
		if err := os.Chmod(filepath.Join(dir, "codex"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+":/usr/bin:/bin")
		for range 2 {
			if text, id, err := Ask(context.Background(), dir, "hi", "", Options{Full: true, Agent: All["codex"], Home: home}); text != "Done." || id != "a" || err != nil {
				t.Fatalf("restricted=%t: %q %q %v", restricted, text, id, err)
			}
		}
		b, _ := os.ReadFile(filepath.Join(dir, "runs"))
		full, own := strings.Count(string(b), "danger-full-access"), strings.Count(string(b), "workspace-write")
		if restricted && (full != 1 || own != 2) || !restricted && (full != 2 || own != 0) {
			t.Errorf("restricted=%t: %d runs with full access and %d in its sandbox", restricted, full, own)
		}
		if _, err := os.Stat(filepath.Join(dir, "went-on")); err == nil {
			t.Error("it went on after it was refused full access")
		}
	}
}
