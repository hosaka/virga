package plan

import (
	"fmt"
	"slices"
	"strings"
)

// Before is a constraint on the order of an operation that works through the
// members one by one, such as an update. It says that the member First comes
// before the member Then. A module returns such constraints from a hook, and
// the owner of the operation sorts the members with [Order].
type Before struct {
	// First and Then are the names of two members. First comes before Then.
	First, Then string

	// Why says why, as a phrase such as "node-3 runs the controller". Virga
	// prints it when the constraints can't all hold.
	Why string
}

// String returns the constraint as an error names it: "<first> before <then>
// (<why>)".
func (b Before) String() string {
	return fmt.Sprintf("%s before %s (%s)", b.First, b.Then, b.Why)
}

// Order returns the members of preferred in an order in which every constraint
// holds. Where the constraints leave a choice, the member that is earlier in
// preferred comes first. A constraint that names a member outside preferred
// counts for nothing.
//
// Order returns an error when preferred has a member twice, and when the
// constraints contradict each other. The error names the constraints that can't
// hold together.
func Order(preferred []string, constraints []Before) ([]string, error) {
	listed := map[string]bool{}

	for _, member := range preferred {
		if listed[member] {
			return nil, fmt.Errorf("member %s is listed twice", member)
		}

		listed[member] = true
	}

	held := slices.DeleteFunc(slices.Clone(constraints), func(b Before) bool { return !listed[b.First] || !listed[b.Then] })

	placed := map[string]bool{}
	ready := func(member string) bool {
		return !placed[member] && !slices.ContainsFunc(held, func(b Before) bool { return b.Then == member && !placed[b.First] })
	}

	ordered := make([]string, 0, len(preferred))

	for len(ordered) < len(preferred) {
		i := slices.IndexFunc(preferred, ready)
		if i < 0 {
			return nil, fmt.Errorf("the order among members can't hold: %s", strings.Join(amongUnplaced(held, placed), ", "))
		}

		placed[preferred[i]] = true
		ordered = append(ordered, preferred[i])
	}

	return ordered, nil
}

func amongUnplaced(constraints []Before, placed map[string]bool) []string {
	var among []string

	for _, b := range constraints {
		if !placed[b.First] && !placed[b.Then] {
			among = append(among, b.String())
		}
	}

	return among
}
