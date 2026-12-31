package people

import (
	"strings"
	"testing"
)

func TestHandleKey(t *testing.T) {
	for in, want := range map[string]string{
		"tel:+15175550100": "+15175550100", "(517) 555-0100": "+15175550100", "1 517 555 0100": "+15175550100",
		"+44 20 7946 0958": "+442079460958", "mailto:Robin@Example.com": "robin@example.com", "12345": "", "": "",
	} {
		if got := HandleKey(in); got != want {
			t.Errorf("handleKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRealNames(t *testing.T) {
	for in, want := range map[string]string{" Robin  K ": "Robin K", "+15550000002": "", "a@b.co": "", "🐾": "", "Zoë": "Zoë", strings.Repeat("a", 41): "", "A\nB": "A B"} {
		if got := RealName(in); got != want {
			t.Errorf("%q is %q, want %q", in, got, want)
		}
	}
}
