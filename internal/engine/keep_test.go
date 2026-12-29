package engine_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

func TestFileKeeper(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	k := engine.FileKeeper(dir)

	docs, err := k.Load(ctx, "f1")
	if err != nil || len(docs) != 0 {
		t.Fatalf("Load of a cluster never saved = %v, %v, want an empty map", docs, err)
	}

	doc := json.RawMessage(`{"pools":[]}`)

	err = k.Save(ctx, "f1", "incusos", doc)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	docs, err = k.Load(ctx, "f1")
	if err != nil || len(docs) != 1 || string(docs["incusos"]) != string(doc) {
		t.Fatalf("Load(f1) = %s, %v, want incusos's %s", docs, err, doc)
	}

	docs, err = k.Load(ctx, "f2")
	if err != nil || len(docs) != 0 {
		t.Fatalf("Load(f2) = %s, %v, want an empty map", docs, err)
	}

	info, err := os.Stat(filepath.Join(dir, "clusters", "f1", "incusos.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the kept file is %v, %v, want it with mode 0600", info, err)
	}

	err = k.Save(ctx, "f1", "incusos", nil)
	if err == nil {
		docs, err = k.Load(ctx, "f1")
	}

	if err != nil || len(docs) != 0 {
		t.Fatalf("Load(f1) after saving no document = %s, %v, want an empty map", docs, err)
	}

	_, err = k.Load(ctx, "")
	if err == nil {
		t.Fatalf("Load of a cluster without a name succeeded")
	}

	err = k.Save(ctx, "", "incusos", doc)
	if err == nil {
		t.Fatalf("Save of a cluster without a name succeeded")
	}

	for _, name := range []string{".", "..", "../f1", "f1/x"} {
		_, err = k.Load(ctx, name)
		if err == nil {
			t.Fatalf("Load of the cluster %q succeeded, want it refused as more than a directory's name", name)
		}

		err = k.Save(ctx, name, "incusos", doc)
		if err == nil {
			t.Fatalf("Save of the cluster %q succeeded, want it refused as more than a directory's name", name)
		}
	}
}

func TestKeepNilRemoves(t *testing.T) {
	keepThenRemove(t, struct{ N int }{1}, nil)
}

func TestKeepTypedNilRemoves(t *testing.T) {
	type app struct{ Name string }

	keepThenRemove(t, []app{{Name: "web"}}, []app(nil))
	keepThenRemove(t, &struct{}{}, (*struct{})(nil))
	keepThenRemove(t, map[string]int{"n": 1}, map[string]int(nil))
}

// keepThenRemove has one step keep doc for module m and a later one keep none, and fails t unless m keeps nothing after them.
func keepThenRemove(t *testing.T, doc, none any) {
	t.Helper()

	k := engine.FileKeeper(t.TempDir())
	target := lab()
	target.ID = "env:lab:1"
	target.Keeper = k

	want, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("json.Marshal(%v): %v", doc, err)
	}

	var before map[string]json.RawMessage

	_, _, err = operate(t, target, newWorld(), engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "keep", Do: func(_ context.Context, a *plan.Action) error {
			return a.Keep("m", doc)
		}})
		p.Step(plan.Step{Name: "remove", Do: func(ctx context.Context, a *plan.Action) error {
			var err error

			before, err = k.Load(ctx, target.ID)
			if err != nil {
				return err
			}

			return a.Keep("m", none)
		}})
	})
	if err != nil || string(before["m"]) != string(want) {
		t.Fatalf("Operate() = %v and before the removal m kept %s, want nil and %s", err, before["m"], want)
	}

	docs, err := k.Load(t.Context(), target.ID)

	_, kept := docs["m"]
	if err != nil || kept {
		t.Fatalf("after keeping %#v Load() = %s, %v, want nothing for m", none, docs, err)
	}
}
