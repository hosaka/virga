package module_test

import (
	"encoding/json"
	"testing"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
)

func TestRehome(t *testing.T) {
	certificate := fake.NewNode(t).Certificate()
	cluster := fingerprint(t, certificate)
	docs := map[string]string{"incusos": `{"pools":[]}`, "cluster": `{"stopped":["web"]}`}

	cases := []struct {
		id    string
		moved bool
	}{
		{"remote:home", true},
		{"", false},
	}

	for _, tc := range cases {
		k := runtime.FileKeeper(t.TempDir())

		for name, doc := range docs {
			err := k.Save(t.Context(), "remote:home", name, json.RawMessage(doc))
			if err != nil {
				t.Fatalf("Save(%s): %v", name, err)
			}
		}

		target := &module.Target{Name: "home", ID: tc.id, Keeper: k}

		err := target.Rehome(t.Context(), certificate)
		if err != nil {
			t.Fatalf("Rehome() of the ID %q: %v", tc.id, err)
		}

		has, lacks := "remote:home", cluster
		if tc.moved {
			has, lacks = cluster, "remote:home"
		}

		kept, err := k.Load(t.Context(), has)
		if err != nil || len(kept) != 2 || string(kept["incusos"]) != docs["incusos"] || string(kept["cluster"]) != docs["cluster"] {
			t.Fatalf("after Rehome() of the ID %q Load(%s) = %s, %v, want both documents", tc.id, has, kept, err)
		}

		kept, err = k.Load(t.Context(), lacks)
		if err != nil || len(kept) != 0 {
			t.Fatalf("after Rehome() of the ID %q Load(%s) = %s, %v, want nothing", tc.id, lacks, kept, err)
		}
	}
}
