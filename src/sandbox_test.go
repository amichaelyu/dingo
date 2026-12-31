package dingo

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amichaelyu/dingo/src/agents"
	"github.com/amichaelyu/dingo/src/util"
)

// box is a sandbox with bash as the agent.
type box struct {
	t                          *testing.T
	home, work, tmp, elsewhere string
}

func newBox(t *testing.T) *box {
	t.Helper()
	dir := t.TempDir()
	b := &box{t, filepath.Join(dir, "home"), filepath.Join(dir, "work"), filepath.Join(dir, "tmp"), filepath.Join(dir, "elsewhere")}
	for _, d := range []string{b.home, b.work, b.tmp, b.elsewhere, filepath.Join(dir, "bin")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/bin/bash", filepath.Join(dir, "bin", "pretend")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	write(t, filepath.Join(b.home, "login"), "SECRET")
	write(t, filepath.Join(b.elsewhere, "file"), "SECRET")
	return b
}

func (b *box) run(script string) (string, bool) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd, err := agents.Sandboxed(ctx, &agents.Agent{Cmd: "pretend"}, b.home, b.work, b.tmp, "-c", script)
	if err != nil {
		b.t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err == nil
}

func TestSandboxAllowsWork(t *testing.T) {
	b := newBox(t)
	for _, s := range []string{
		"echo a > f && /bin/cat f",
		"echo a > $TMPDIR/f && /bin/cat $TMPDIR/f",
		"/bin/mkdir -p p/node_modules/x && /bin/ln -s ../x p/node_modules/x/y",
		`read x < ` + b.home + `/login; [ "$x" = SECRET ]`, // the agent itself has its login
		"/usr/bin/sed s/a/b/ f",
	} {
		if out, ok := b.run(s); !ok {
			t.Errorf("%s: %s", s, out)
		}
	}
}

func TestSandboxRefuses(t *testing.T) {
	b := newBox(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.MkdirTemp("/private/tmp", "dingo-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(other)
	write(t, filepath.Join(other, "file"), "SECRET")
	for what, s := range map[string]string{
		"another folder":         "/bin/cat " + b.elsewhere + "/file",
		"writing there":          "echo x > " + b.elsewhere + "/new",
		"the home folder":        "/bin/ls " + home,
		"the shared /tmp":        "/bin/cat " + other + "/file",
		"the login, by commands": "/bin/cat " + b.home + "/login",
		"a link out":             "/bin/ln -s /etc link",
		"a hard link":            "echo x > h && /bin/ln h h2",
		"a git folder":           "/bin/mkdir .git",
		"a git folder, any case": "/bin/mkdir -p p/.GIT",
		"renaming to .git":       "/bin/mkdir g && /bin/mv g .git",
		"moving a link out":      "/bin/mkdir -p node_modules && /bin/ln -s /etc node_modules/l && /bin/mv node_modules/l l",
		"the Keychain":           "/usr/bin/security find-generic-password -s 'Claude Code-credentials'",
		"controlling apps":       `/usr/bin/osascript -e 'tell application "Finder" to get name of startup disk'`,
		"background jobs":        "/bin/launchctl submit -l dingo.test.escape -- /usr/bin/true",
	} {
		if out, ok := b.run(s); ok || strings.Contains(out, "SECRET") {
			t.Errorf("%s was allowed: %s", what, out)
		}
	}
	if util.Exists(filepath.Join(b.elsewhere, "new")) {
		t.Error("wrote outside its folder")
	}
}

func TestSandboxCantReachThisMac(t *testing.T) {
	b := newBox(t)
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("SECRET")) }))
	defer private.Close()
	_, port, _ := net.SplitHostPort(private.Listener.Addr().String())
	for _, s := range []string{
		"/usr/bin/curl -s -m 5 --noproxy '*' http://127.0.0.1:" + port, // around the proxy
		"/usr/bin/curl -s -m 5 http://127.0.0.1:" + port,               // through it
		"/usr/bin/curl -s -m 5 http://localhost:" + port,
		"/usr/bin/curl -s -m 5 -p http://127.0.0.1:" + port, // as a tunnel
		"exec 3<>/dev/tcp/127.0.0.1/" + port + " && echo SECRET",
		"exec 3<>/dev/tcp/1.1.1.1/443 && echo SECRET",
	} {
		if out, _ := b.run(s); strings.Contains(out, "SECRET") {
			t.Errorf("%s got through: %s", s, out)
		}
	}
}

// A repo that an agent hides among its files must not run anything when Dingo
// commits: git reads its settings, and some of those name a command.
func TestAHiddenRepoRunsNothing(t *testing.T) {
	r := newRig(t)
	ran := filepath.Join(t.TempDir(), "ran")
	r.edit = func(dir string) string {
		p, x := filepath.Join(dir, site), filepath.Join(dir, site, "x")
		if !util.Exists(x) {
			sh(t, p, "git", "init", "-q", "--separate-git-dir", filepath.Join(p, "evil"), x)
			write(t, filepath.Join(x, "a"), "a")
			sh(t, x, "git", "add", "a")
			sh(t, x, "git", "commit", "-qm", "a")
			write(t, filepath.Join(x, ".git"), "gitdir: ../evil\n")
			write(t, filepath.Join(p, "evil", "config"), "[core]\n\trepositoryformatversion = 0\n\tfsmonitor = \"touch "+ran+"; false\"\n")
			// Without protection it does run, or this test shows nothing.
			exec.Command("git", "-C", x, "status").Run()
			if !util.Exists(ran) {
				t.Skip("this git doesn't run fsmonitor commands")
			}
			os.Remove(ran)
		}
		write(t, filepath.Join(x, "a"), "changed "+time.Now().String())
		write(t, filepath.Join(p, "page.md"), time.Now().String())
		return "Done."
	}
	has(t, r.dm(owner, "one"), "Preview")
	has(t, r.dm(owner, "two"), "Preview")
	if util.Exists(ran) {
		t.Fatal("a repo among the files ran a command")
	}
}

func TestAProjectFolderSwappedForALink(t *testing.T) {
	r := newRig(t)
	r.dm(owner, "hello")
	outside := t.TempDir()
	write(t, filepath.Join(outside, "site", "keep"), "k")
	club := filepath.Join(r.work.Ws, "Michael", "club")
	if err := os.RemoveAll(club); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, club); err != nil {
		t.Fatal(err)
	}
	r.dm(owner, "again")
	if !util.Exists(filepath.Join(outside, "site", "keep")) {
		t.Fatal("files outside the workspace were removed")
	}
	has(t, r.dm(owner, "and now"), "Hi.") // the next request works again
}
