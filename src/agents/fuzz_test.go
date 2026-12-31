package agents

import (
	"net/netip"
	"slices"
	"testing"
)

func FuzzAgentAnswers(f *testing.F) {
	for _, s := range []string{`{"result":"a","session_id":"b"}`, `{"type":"turn.completed"}`, `{"status":"SUCCESS"}`, "null", "[]", "{", `{"type":"item.completed","item":null}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, out []byte) {
		for name, a := range All {
			if text, _, err := a.answer(out); err != nil && text != "" {
				t.Fatalf("%s: both an answer and %v", name, err)
			}
		}
	})
}

func FuzzPublic(f *testing.F) {
	f.Add([]byte{192, 168, 0, 3})
	f.Add(netip.MustParseAddr("64:ff9b::c0a8:102").AsSlice())
	private := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("169.254.0.0/16")}
	f.Fuzz(func(t *testing.T, b []byte) {
		a, ok := netip.AddrFromSlice(b)
		if !ok || !a.Is4() {
			return
		}
		v4 := a.As4()
		inside := slices.ContainsFunc(private, func(p netip.Prefix) bool { return p.Contains(a) })
		mapped := [16]byte{10: 0xff, 11: 0xff, 12: v4[0], 13: v4[1], 14: v4[2], 15: v4[3]}
		nat := [16]byte{0: 0, 1: 0x64, 2: 0xff, 3: 0x9b, 12: v4[0], 13: v4[1], 14: v4[2], 15: v4[3]}
		sixTo4 := [16]byte{0: 0x20, 1: 0x02, 2: v4[0], 3: v4[1], 4: v4[2], 5: v4[3]}
		if inside && (public(a) || public(netip.AddrFrom16(mapped))) {
			t.Fatalf("%s counts as public", a)
		}
		if public(netip.AddrFrom16(nat)) || public(netip.AddrFrom16(sixTo4)) {
			t.Fatalf("a way around for %s", a)
		}
	})
}
