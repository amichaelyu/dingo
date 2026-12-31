package agents

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestAgentAnswers(t *testing.T) {
	for _, x := range []struct{ agent, out, text, id, said string }{
		{"claude", `{"result":"Hi","session_id":"c1"}`, "Hi", "c1", ""},
		{"claude", `{"result":"Not logged in","session_id":"c1","is_error":true}`, "", "c1", "Not logged in"},
		{"codex", "noise\n" + `{"type":"thread.started","thread_id":"t1"}` + "\n" + `{"type":"error","message":"Reconnecting"}` + "\n" +
			`{"type":"item.completed","item":{"type":"agent_message","text":"first"}}` + "\n" + `{"type":"item.completed","item":{"type":"agent_message","text":"Hi"}}` + "\n" + `{"type":"turn.completed"}`, "Hi", "t1", ""},
		{"codex", `{"type":"thread.started","thread_id":"t1"}` + "\n" + `{"type":"turn.failed","error":{"message":"limit"}}`, "", "t1", "limit"},
		{"agy", `{"conversation_id":"a1","status":"SUCCESS","response":"Hi"}`, "Hi", "a1", ""},
		{"agy", `{"conversation_id":"a1","status":"ERROR","error":"quota"}`, "", "a1", "ERROR quota"},
	} {
		text, id, err := All[x.agent].answer([]byte(x.out))
		var said Error
		errors.As(err, &said)
		if text != x.text || id != x.id || said.Text != x.said || (err != nil) != (x.said != "") {
			t.Errorf("%s: got %q %q %v", x.agent, text, id, err)
		}
	}
	for name, a := range All {
		if _, _, err := a.answer(nil); err == nil {
			t.Errorf("%s: no output counts as an answer", name)
		}
	}
}

func TestAgentsNeverAskForPermission(t *testing.T) {
	o := Options{Rules: "RULES \"quoted\"", Tmp: "/private/tmp/dingo/x"}
	for name, flag := range map[string]string{"claude": "--dangerously-skip-permissions", "agy": "--dangerously-skip-permissions", "codex": `default_permissions="dingo"`} {
		for _, resume := range []string{"", "id-1"} {
			args, stdin := All[name].Ask("do it", resume, o)
			all := strings.Join(args, " ") + stdin
			if !slices.Contains(args, flag) || !strings.Contains(all, "do it") || !strings.Contains(all, "RULES") || strings.Contains(all, "id-1") != (resume != "") {
				t.Errorf("%s: %q", name, args)
			}
		}
	}
	// In its own sandbox, Codex gets the limits that ours sets.
	args, _ := All["codex"].Ask("x", "", o)
	all := strings.Join(args, " ")
	for _, s := range []string{`"/private/tmp"="deny"`, `"/private/tmp/dingo/x"="write"`, "allow_local_binding=false", "--ignore-user-config"} {
		has(t, all, s)
	}
	if strings.Contains(all, "bypass") {
		t.Error("Codex runs without a sandbox")
	}
}

func TestPublicAddresses(t *testing.T) {
	for a, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true, "100.63.0.1": true, "172.32.0.1": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.2": false, "100.64.0.1": false,
		"100.100.1.2": false, "169.254.169.254": false, "0.0.0.0": false, "255.255.255.255": false, "224.0.0.1": false,
		"::": false, "::1": false, "fe80::1": false, "fd7a:115c:a1e0::1": false,
		"::ffff:192.168.1.2": false, "64:ff9b::c0a8:102": false, "2002:c0a8:102::": false, "::127.0.0.1": false,
	} {
		if got := public(netip.MustParseAddr(a)); got != want {
			t.Errorf("public(%s) = %t", a, got)
		}
	}
}
