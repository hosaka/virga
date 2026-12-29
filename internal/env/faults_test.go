package env

import (
	"errors"
	"testing"
)

func TestLostValue(t *testing.T) {
	got := lostValue([]string{"node-2", "node-1"})
	if got != `["node-1","node-2"]` {
		t.Fatalf(`lostValue(node-2, node-1) = %q, want ["node-1","node-2"]`, got)
	}

	got = lostValue(nil)
	if got != "" {
		t.Fatalf(`lostValue(nil) = %q, want ""`, got)
	}
}

func TestContinueFrom(t *testing.T) {
	got, err := continueFrom("waiting")
	if err != nil || got != "continued" {
		t.Fatalf(`continueFrom("waiting") = %q, %v, want "continued"`, got, err)
	}

	for _, value := range []string{"", "continued", "x"} {
		got, err := continueFrom(value)
		if !errors.Is(err, ErrNotWaiting) || got != "" {
			t.Fatalf("continueFrom(%q) = %q, %v, want ErrNotWaiting", value, got, err)
		}
	}
}
