package plan

import (
	"fmt"
	"slices"
	"strings"
)

// Before says that member First comes before member Then where an operation works through the members one by one.
type Before struct {
	First, Then string
	Why         string // "node-3 runs the controller"
}

// String is the constraint as a refusal names it.
func (b Before) String() string {
	return fmt.Sprintf("%s before %s (%s)", b.First, b.Then, b.Why)
}

// Order is preferred sorted so every constraint holds, taking at each place the first of preferred whose predecessors are placed.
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
