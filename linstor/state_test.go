package linstor_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/linstor"
)

func TestObserveWhatIsKept(t *testing.T) {
	target, c := newTarget(t), formed(t, threeNodes(t), "")

	part, err := linstor.Module{}.Observe(t.Context(), target, c, json.RawMessage(noted))
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	want := linstor.Kept{Ran: map[string][]cluster.KeptInstance{"node-1": {{Project: "default", Name: "app"}, {Project: "default", Name: "away"}, {Project: "default", Name: "other"}}}}

	c.SetPart("linstor", part)

	if !reflect.DeepEqual(linstor.From(c).Kept, want) {
		t.Errorf("the part keeps %+v, want %+v", linstor.From(c).Kept, want)
	}

	// A record holds the part as JSON.
	data, err := json.Marshal(part)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	decoded, err := linstor.Module{}.DecodePart(data)
	if err != nil || !reflect.DeepEqual(decoded, part) {
		t.Errorf("DecodePart(%s) = %+v, %v, want the part", data, decoded, err)
	}

	_, err = linstor.Module{}.Observe(t.Context(), target, c, json.RawMessage("{"))
	if err == nil || !strings.HasPrefix(err.Error(), "what linstor kept: ") {
		t.Errorf("Observe with a kept document that doesn't parse = %v, want an error about what linstor kept", err)
	}
}
