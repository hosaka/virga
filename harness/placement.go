package harness

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"testing"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/stagedcopy"
	"hosaka.cc/virga/seam"
)

// Placement edits the placement of the repository for the rest of the scenario.
// The placement is the file of your OpenTofu code that says which member of the
// cluster runs what. The seam manifest of the setup names the file.
//
// fn gets an empty [seam.Placement] and calls its Set for each attribute to
// change, with the name of the attribute and the name of a member:
//
//	c.Placement(t, func(p *seam.Placement) {
//		p.Set("app_member", "node-3")
//	})
//
// Placement changes nothing on the cluster, and the file in the repository
// stays as it is. Virga makes the edits in each staged copy from now on. The
// staged copy is the copy of the repository that Virga runs tofu on, so an edit
// counts when a later operation runs tofu, such as virga tofu apply. The edits
// of earlier calls stay, and a later edit of an attribute replaces an earlier
// one.
//
// Placement fails the test when the setup has no seam manifest, when the
// manifest names no placement file, and when the file doesn't have an attribute
// that fn set as a string in quotes.
func (c *Cluster) Placement(t testing.TB, fn func(p *seam.Placement)) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	var p seam.Placement

	fn(&p)

	edits := c.run.Placement()
	for _, edit := range p.Edits() {
		edits = slices.DeleteFunc(edits, func(e seam.Edit) bool { return e.Name == edit.Name })
		edits = append(edits, edit)
	}

	err := checkPlacement(t.Context(), c.seam, edits)
	if err != nil {
		c.fail(t, fmt.Errorf("editing the placement: %w", err))
	}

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

	repo, staged, err := engine.Repository(ctx, m, "")
	if err != nil {
		return err
	}

	name := path.Join(m.Root, m.Placement)

	at := slices.IndexFunc(staged, func(e stagedcopy.Entry) bool { return e.Path == name })
	if at < 0 {
		return fmt.Errorf("the placement file %s isn't among the files Virga stages", name)
	}

	content, err := stagedcopy.Read(repo, staged[at])
	if err != nil {
		return err
	}

	return stagedcopy.CheckEdits(name, content, edits)
}
