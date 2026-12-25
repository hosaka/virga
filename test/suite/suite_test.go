package suite

import (
	"testing"
)

func TestKeptPlace(t *testing.T) {
	for name, want := range map[string]int{"sys-kept": 1, "sys-kept-2": 2, "sys-kept-12": 12} {
		number, ok := KeptPlace(name)
		if !ok || number != want {
			t.Errorf("KeptPlace(%q) = %d, %v, want %d", name, number, ok, want)
		}
	}

	for _, name := range []string{"sys-kept-", "sys-kept-0", "sys-kept-1", "sys-kept-02", "sys-kept-x", "sys-kept2", "sys-1a2b3c4d"} {
		number, ok := KeptPlace(name)
		if ok {
			t.Errorf("KeptPlace(%q) = %d, want none", name, number)
		}
	}
}
