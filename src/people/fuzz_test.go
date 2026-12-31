package people

import "testing"

func FuzzHandles(f *testing.F) {
	for _, s := range []string{"+1 (555) 000-0002", "5550000002", "Robin@Example.com", "mailto:a@b", "slack:U1", "tel:+44 20 7946 0958", "+", ":", "a:"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if k := HandleKey(s); k != "" && HandleKey(k) != k {
			t.Fatalf("%q becomes %q, which becomes %q", s, k, HandleKey(k))
		}
	})
}
