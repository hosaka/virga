package harness

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"testing"

	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/seam"
)

// Placement makes the edits fn sets, and every one made before, in each copy staged from now on, a later edit of a name in place of an earlier. The placement file in the repository stays as it is. It fails the test when the setup has no placement file or the file has no string of that name.
func (c *Cluster) Placement(t testing.TB, fn func(p *seam.Placement)) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	var p seam.Placement

	fn(&p)

	edits := slices.Clone(c.placement)
	for _, edit := range p.Edits() {
		edits = slices.DeleteFunc(edits, func(e seam.Edit) bool { return e.Name == edit.Name })
		edits = append(edits, edit)
	}

	err := checkPlacement(t.Context(), c.seam, edits)
	if err != nil {
		c.fail(t, fmt.Errorf("editing the placement: %w", err))
	}

	c.placement = edits
	c.run.SetPlacement(edits)
}

// checkPlacement refuses edits that the placement file of the repository can't take, once the repository has passed m's check.
func checkPlacement(ctx context.Context, m *seam.Manifest, edits []seam.Edit) error {
	switch {
	case m == nil:
		return errors.New("this setup has no seam manifest")
	case m.Placement == "":
		return errors.New("the seam manifest names no placement file")
	}

	repo, staged, err := runtime.Repository(ctx, m, "")
	if err != nil {
		return err
	}

	name := path.Join(m.Root, m.Placement)

	at := slices.IndexFunc(staged, func(e seam.Entry) bool { return e.Path == name })
	if at < 0 {
		return fmt.Errorf("the placement file %s isn't among the files Virga stages", name)
	}

	content, err := seam.Read(repo, staged[at])
	if err != nil {
		return err
	}

	return seam.CheckEdits(name, content, edits)
}
