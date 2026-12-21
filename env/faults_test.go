package env

import (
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
