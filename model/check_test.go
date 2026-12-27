package model_test

import (
	"errors"
	"testing"

	"hosaka.cc/virga/model"
)

func TestUnjudged(t *testing.T) {
	reason := model.WontRecover(errors.New("no route"))
	err := model.Unjudged(reason, "a")

	on, unjudged := model.WaitsOn(err)
	if on != "a" || !unjudged || err.Error() != "no route" || !errors.Is(err, reason) || !errors.Is(err, model.ErrWontRecover) {
		t.Fatalf("Unjudged(%v, a) = %v, which waits on %q %t, want one with the text and the marks of its reason that waits on a", reason, err, on, unjudged)
	}

	if model.Unjudged(nil, "a") != nil {
		t.Error("Unjudged(nil, a) isn't nil")
	}

	// Beside the marked error there is a reason of its own.
	for _, other := range []error{nil, reason, errors.Join(err, errors.New("too old"))} {
		on, unjudged = model.WaitsOn(other)
		if on != "" || unjudged {
			t.Errorf("WaitsOn(%v) = %q, %t, want no gate and false", other, on, unjudged)
		}
	}
}
