package canontest

import (
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
)

// Generated makes documents for the generated tests of the design's section "Testing",
// under "Canonical form". A member named "vol" is volatile wherever it is, and a member
// named "seq" is a list declared ordered. Every other list is a bag.
type Generated struct {
	Rand *rand.Rand

	// volatile and ordered collect the paths of the members made so far, as text.
	// Paths returns them.
	volatile map[string]bool
	ordered  map[string]bool
}

// NewGenerated returns a generator, and logs its seed so that a failure can be run
// again.
func NewGenerated(t *testing.T) *Generated {
	t.Helper()

	seed := rand.Uint64() //nolint:gosec // test data, which needs no secrecy
	t.Logf("the seed of the generated documents is %d", seed)
	return &Generated{
		Rand:     rand.New(rand.NewPCG(seed, 0)), //nolint:gosec // test data, made again from the logged seed
		volatile: map[string]bool{},
		ordered:  map[string]bool{},
	}
}

// Pick returns one of the texts.
func (g *Generated) Pick(from ...string) string { return from[g.Rand.IntN(len(from))] }

// Forget drops the paths made so far, before the documents of another pair are made.
func (g *Generated) Forget() {
	g.volatile, g.ordered = map[string]bool{}, map[string]bool{}
}

// scalar returns one of a few values, so that lists hold duplicates.
func (g *Generated) scalar() any {
	switch g.Rand.IntN(5) {
	case 0:
		return nil
	case 1:
		return g.Rand.IntN(2) == 0
	case 2:
		return float64(g.Rand.IntN(4))
	default:
		return g.Pick("a", "b", "c", "d")
	}
}

// Object returns an object for a path, with members down to a depth.
func (g *Generated) Object(path string, depth int) map[string]any {
	made := map[string]any{}
	for range g.Rand.IntN(5) {
		name := g.Pick("id", "name", "size", "state", "rules", "items", "seq")
		made[name] = g.member(path, name, depth)
	}
	if g.Rand.IntN(3) == 0 {
		made["vol"] = g.member(path, "vol", depth)
	}
	return made
}

// member returns a value for the member of a name in the object at a path.
func (g *Generated) member(path, name string, depth int) any {
	at := name
	if path != "" {
		at = path + "." + name
	}
	switch {
	case name == "vol":
		g.volatile[at] = true
		return float64(g.Rand.IntN(1000))
	case name == "seq":
		g.ordered[at] = true
		return g.List(at, depth)
	case depth > 0 && g.Rand.IntN(3) == 0:
		return g.List(at, depth)
	case depth > 0 && g.Rand.IntN(3) == 0:
		return g.Object(at, depth-1)
	default:
		return g.scalar()
	}
}

// List returns a list for a path, with elements down to a depth.
func (g *Generated) List(path string, depth int) []any {
	made := []any{}
	for range g.Rand.IntN(5) {
		made = append(made, g.element(path, depth))
	}
	return made
}

func (g *Generated) element(path string, depth int) any {
	if depth > 0 && g.Rand.IntN(3) == 0 {
		return g.Object(path+"[*]", depth-1)
	}
	return g.scalar()
}

// Changed returns a copy of an object with some members removed, replaced or added,
// and the same done to what it holds.
func (g *Generated) Changed(object map[string]any, path string, depth int) map[string]any {
	made := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(object)) {
		switch value := object[name]; g.Rand.IntN(8) {
		case 0:
		case 1:
			made[name] = g.member(path, name, depth)
		default:
			made[name] = g.changedValue(value, path, name, depth)
		}
	}
	if g.Rand.IntN(3) == 0 {
		name := g.Pick("id", "name", "size", "state", "rules", "items", "seq", "vol")
		made[name] = g.member(path, name, depth)
	}
	return made
}

func (g *Generated) changedValue(value any, path, name string, depth int) any {
	at := name
	if path != "" {
		at = path + "." + name
	}
	switch value := value.(type) {
	case map[string]any:
		return g.Changed(value, at, depth-1)
	case []any:
		return g.changedList(value, at, depth)
	default:
		return value
	}
}

// changedList returns a copy of a list in another order, with some elements removed,
// doubled or added.
func (g *Generated) changedList(list []any, path string, depth int) []any {
	made := []any{}
	for _, element := range list {
		switch g.Rand.IntN(8) {
		case 0:
		case 1:
			made = append(made, element, element)
		default:
			made = append(made, element)
		}
	}
	if g.Rand.IntN(3) == 0 {
		made = append(made, g.element(path, depth))
	}
	g.Rand.Shuffle(len(made), func(i, j int) { made[i], made[j] = made[j], made[i] })
	return made
}

// Reordered returns the same resource as a provider might return it on another day:
// every bag in another order, and every volatile member with a new value.
func (g *Generated) Reordered(value any, name string) any {
	switch value := value.(type) {
	case map[string]any:
		// The members are taken in the order of their names, so that a seed gives the
		// same documents on every run.
		made := map[string]any{}
		for _, member := range slices.Sorted(maps.Keys(value)) {
			made[member] = g.Reordered(value[member], member)
		}
		return made
	case []any:
		made := make([]any, 0, len(value))
		for _, element := range value {
			made = append(made, g.Reordered(element, ""))
		}
		if name != "seq" {
			g.Rand.Shuffle(len(made), func(i, j int) { made[i], made[j] = made[j], made[i] })
		}
		return made
	default:
		if name == "vol" {
			return float64(g.Rand.IntN(1000) + 1000)
		}
		return value
	}
}
