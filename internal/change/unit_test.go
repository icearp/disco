package change_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"iter"
	"slices"
	"testing"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/change/changetest"
)

// errStub is the error of a stub inventory that was told to fail.
var errStub = errors.New("the stub inventory fails here")

// stub is an inventory that holds what a test gives it, records the steps it is
// handed, and fails in one call of the one method the test names.
type stub struct {
	arrivals  []change.Arrival
	missing   []change.Stored
	newOrGone []change.Stored
	logged    []change.Change
	steps     []change.Step

	// askedLogged holds each ResourceId that Logged was called with.
	askedLogged []string

	// failing names the method that fails, and failingCall says which call of it
	// does, counted from 1.
	failing     string
	failingCall int
	calls       map[string]int
}

func (s *stub) failure(method string) error {
	if s.calls == nil {
		s.calls = map[string]int{}
	}
	s.calls[method]++
	if s.failing == method && s.calls[method] == s.failingCall {
		return errStub
	}
	return nil
}

func (s *stub) Arrivals(context.Context) iter.Seq2[change.Arrival, error] {
	return func(yield func(change.Arrival, error) bool) {
		if err := s.failure("Arrivals"); err != nil {
			yield(change.Arrival{}, err)
			return
		}
		for _, arrival := range s.arrivals {
			if !yield(arrival, nil) {
				return
			}
		}
	}
}

func (s *stub) Missing(context.Context) iter.Seq2[change.Stored, error] {
	return func(yield func(change.Stored, error) bool) {
		if err := s.failure("Missing"); err != nil {
			yield(change.Stored{}, err)
			return
		}
		for _, gone := range s.missing {
			if !yield(gone, nil) {
				return
			}
		}
	}
}

func (s *stub) NewOrGone(context.Context, string, string) ([]change.Stored, error) {
	return s.newOrGone, s.failure("NewOrGone")
}

func (s *stub) Logged(_ context.Context, resourceId string) ([]change.Change, error) {
	s.askedLogged = append(s.askedLogged, resourceId)
	var found []change.Change
	for _, logged := range s.logged {
		if logged.ResourceId == resourceId {
			found = append(found, logged)
		}
	}
	return found, s.failure("Logged")
}

func (s *stub) Apply(_ context.Context, step change.Step) error {
	s.steps = append(s.steps, step)
	return s.failure("Apply")
}

// hashed returns a version with its content hash under a schema.
func hashed(t *testing.T, schema change.Schema, version change.Version) change.Version {
	t.Helper()

	hash, err := schema.ContentHash(version)
	if err != nil {
		t.Fatalf("ContentHash gave the error %v", err)
	}
	version.ContentHash = hash
	return version
}

func parsed(t *testing.T, texts ...string) []canon.Path {
	t.Helper()

	paths := make([]canon.Path, 0, len(texts))
	for _, text := range texts {
		path, err := canon.ParsePath(text)
		if err != nil {
			t.Fatalf("ParsePath gave the error %v", err)
		}
		paths = append(paths, path)
	}
	return paths
}

// renamedPart returns an inventory in which a complete unit misses a part with a
// unique ID, and this scan has logged, as new, a part with that unique ID under
// another parent.
func renamedPart(t *testing.T, schema change.Schema, gone change.Version) stub {
	t.Helper()

	arrived := hashed(t, schema, change.Version{ResourceId: "part/new", ResourceType: "T::Part", ParentResourceId: "thing/new", UniqueId: "u-1"})
	return stub{
		missing:   []change.Stored{{Version: gone, Schema: schema, Live: true}},
		newOrGone: []change.Stored{{Version: arrived, Schema: schema, Live: true}},
	}
}

// TestApplyReturnsTheInventorysError covers every read and the write of the
// inventory: an error from any of them ends the unit's rules with that error.
func TestApplyReturnsTheInventorysError(t *testing.T) {
	t.Parallel()

	schema := change.Schema{Hash: "v1"}
	child := hashed(t, schema, change.Version{ResourceId: "part/a", ResourceType: "T::Part", ParentResourceId: "thing/a", UniqueId: "u-1"})
	live := change.Stored{Version: child, Schema: schema, Live: true}
	gone := hashed(t, schema, change.Version{ResourceId: "part/old", ResourceType: "T::Part", ParentResourceId: "thing/old", UniqueId: "u-1"})
	parentReplaced := []change.Change{{ChangeType: change.Replaced, ResourceId: "thing/a"}}
	for _, failing := range []struct {
		about     string
		method    string
		call      int
		inventory stub
	}{
		{about: "the unit's records", method: "Arrivals", call: 1},
		{about: "the step for a new record", method: "Apply", call: 1, inventory: stub{arrivals: []change.Arrival{{Record: child}}}},
		{about: "the unique ID of a new record", method: "NewOrGone", call: 1, inventory: stub{arrivals: []change.Arrival{{Record: child}}}},
		{about: "the changes of a record's parent", method: "Logged", call: 1, inventory: stub{arrivals: []change.Arrival{{Record: child, Live: &live}}}},
		{
			about: "the changes of a child of a replaced parent", method: "Logged", call: 2,
			inventory: stub{arrivals: []change.Arrival{{Record: child, Live: &live}}, logged: parentReplaced},
		},
		{about: "what the unit did not send", method: "Missing", call: 1},
		{about: "the step for a resource that is gone", method: "Apply", call: 1, inventory: stub{missing: []change.Stored{{Live: true}}}},
		{about: "the unique ID of a resource that is gone", method: "NewOrGone", call: 1, inventory: renamedPart(t, schema, gone)},
		{about: "the changes of the other half's parent", method: "Logged", call: 1, inventory: renamedPart(t, schema, gone)},
		{about: "the step for a renamed resource", method: "Apply", call: 1, inventory: renamedPart(t, schema, gone)},
	} {
		// Every flow ends with no error when nothing fails, so the error below is that
		// of the failing call.
		working := failing.inventory
		if err := change.Apply(t.Context(), &working, change.Unit{Complete: true, Schema: schema}); err != nil {
			t.Fatalf("before a read of %s fails, Apply gave the error %v", failing.about, err)
		}
		if working.calls[failing.method] < failing.call {
			t.Fatalf("for %s, %s was called %d times, want at least %d", failing.about, failing.method, working.calls[failing.method], failing.call)
		}
		broken := failing.inventory
		broken.failing, broken.failingCall = failing.method, failing.call
		if err := change.Apply(t.Context(), &broken, change.Unit{Complete: true, Schema: schema}); !errors.Is(err, errStub) {
			t.Errorf("when the inventory fails at %s, Apply gave %v, want the inventory's error", failing.about, err)
		}
	}
}

// TestApplyAsksOnlyAboutResources covers a record with no parent: the rules ask the
// inventory about no ResourceId that is empty.
func TestApplyAsksOnlyAboutResources(t *testing.T) {
	t.Parallel()

	schema := change.Schema{Hash: "v1"}
	alone := hashed(t, schema, change.Version{ResourceId: "thing/a", ResourceType: "T::Thing"})
	live := stub{arrivals: []change.Arrival{{Record: alone, Live: &change.Stored{Version: alone, Schema: schema, Live: true}}}}
	if err := change.Apply(t.Context(), &live, change.Unit{Schema: schema}); err != nil {
		t.Fatalf("Apply gave the error %v", err)
	}
	if len(live.askedLogged) != 0 {
		t.Errorf("for a live record with no parent the rules asked what was logged for %q, want no question", live.askedLogged)
	}

	gone := hashed(t, schema, change.Version{ResourceId: "part/old", ResourceType: "T::Part", UniqueId: "u-1"})
	renamed := renamedPart(t, schema, gone)
	renamed.newOrGone[0].ParentResourceId = ""
	if err := change.Apply(t.Context(), &renamed, change.Unit{Complete: true, Schema: schema}); err != nil {
		t.Fatalf("Apply gave the error %v", err)
	}
	if len(renamed.askedLogged) != 0 {
		t.Errorf("for a renamed resource with no parent the rules asked what was logged for %q, want no question", renamed.askedLogged)
	}
}

// TestApplyHandsOverItsSteps covers what a store gets for each kind of record: the
// record itself, so that it can write the row or refresh the stored copy, and the
// ResourceId of a resource that is gone.
func TestApplyHandsOverItsSteps(t *testing.T) {
	t.Parallel()

	schema := change.Schema{Hash: "v1", Volatile: parsed(t, "Seen")}
	version := func(resourceId, properties string) change.Version {
		return hashed(t, schema, change.Version{ResourceId: resourceId, ResourceType: "T::Thing", Properties: jsontext.Value(properties)})
	}
	stored := func(resourceId, properties string) *change.Stored {
		return &change.Stored{Version: version(resourceId, properties), Schema: schema, Live: true}
	}
	inventory := stub{
		arrivals: []change.Arrival{
			{Record: version("thing/new", `{"Size":1}`)},
			{Record: version("thing/seen", `{"Size":1,"Seen":2}`), Live: stored("thing/seen", `{"Size":1,"Seen":1}`)},
			{Record: version("thing/edited", `{"Size":2}`), Live: stored("thing/edited", `{"Size":1}`)},
		},
		missing: []change.Stored{*stored("thing/gone", `{"Size":1}`)},
	}
	if err := change.Apply(t.Context(), &inventory, change.Unit{Complete: true, CompletedBefore: true, Schema: schema}); err != nil {
		t.Fatalf("Apply gave the error %v", err)
	}

	type handed struct {
		action     change.Action
		changeType change.Type
		resourceId string
		properties string
	}
	var got []handed
	for _, step := range inventory.steps {
		got = append(got, handed{step.Action, step.ChangeType, step.Record.ResourceId + step.From, string(step.Record.Properties)})
	}
	want := []handed{
		{change.Add, change.Created, "thing/new", `{"Size":1}`},
		{change.Keep, "", "thing/seen", `{"Size":1,"Seen":2}`},
		{change.Revise, change.Modified, "thing/edited", `{"Size":2}`},
		{change.Remove, "", "thing/gone", ``},
	}
	if !slices.Equal(got, want) {
		t.Errorf("the steps are\n%+v\nwant\n%+v", got, want)
	}
}

// TestApplyRefusesAnUnknownReplacement covers a catalog that states, as what shows a
// replacement, something the design does not name.
func TestApplyRefusesAnUnknownReplacement(t *testing.T) {
	t.Parallel()

	schema := change.Schema{Hash: "v1"}
	record := hashed(t, schema, change.Version{ResourceId: "thing/a", ResourceType: "T::Thing"})
	inventory := stub{arrivals: []change.Arrival{{Record: record, Live: &change.Stored{Version: record, Schema: schema, Live: true}}}}
	unit := change.Unit{Schema: schema, Replacement: map[string]string{"T::Thing": "Etag"}}
	if err := change.Apply(t.Context(), &inventory, unit); !errors.Is(err, change.ErrUnknownReplacement) {
		t.Errorf("Apply gave %v, want ErrUnknownReplacement", err)
	}
	if len(inventory.steps) != 0 {
		t.Errorf("Apply handed over %d steps for the record, want none", len(inventory.steps))
	}
}

// TestApplyReplacesAChildOnce covers a child whose parent this scan replaced, when the
// child's unit is tried again: a child whose row this scan wrote is already the child
// of the new parent, and any other child is Replaced.
func TestApplyReplacesAChildOnce(t *testing.T) {
	t.Parallel()

	schema := change.Schema{Hash: "v1"}
	child := hashed(t, schema, change.Version{ResourceId: "part/a", ResourceType: "T::Part", ParentResourceId: "thing/a"})
	for logged, want := range map[change.Type]change.Action{
		"":                 change.Replace,
		change.Modified:    change.Replace,
		change.Rebaselined: change.Replace,
		change.Created:     change.Keep,
		change.Discovered:  change.Keep,
		change.Replaced:    change.Keep,
		change.Renamed:     change.Keep,
		change.Moved:       change.Keep,
	} {
		inventory := stub{
			arrivals: []change.Arrival{{Record: child, Live: &change.Stored{Version: child, Schema: schema, Live: true}}},
			logged:   []change.Change{{ChangeType: change.Replaced, ResourceId: "thing/a"}},
		}
		if logged != "" {
			inventory.logged = append(inventory.logged, change.Change{ChangeType: logged, ResourceId: "part/a"})
		}
		if err := change.Apply(t.Context(), &inventory, change.Unit{Schema: schema}); err != nil {
			t.Fatalf("Apply gave the error %v", err)
		}
		if len(inventory.steps) != 1 || inventory.steps[0].Action != want {
			t.Errorf("for a child that this scan logged as %q the steps are %+v, want one %s", logged, inventory.steps, want)
		}
	}
}

// TestApplyReturnsACompareError covers a version that cannot be compared: the unit's
// rules end with the error, and hand over no step for the resource.
func TestApplyReturnsACompareError(t *testing.T) {
	t.Parallel()

	schema := change.Schema{Hash: "v1"}
	broken := change.Version{
		ResourceId: "thing/a", ResourceType: "T::Part", UniqueId: "u-1", ContentHash: [32]byte{1},
		Relationships: []change.Edge{{PropertyPath: "Target..Id", RelationshipType: "References", TargetResourceId: "thing/b"}},
	}
	sound := hashed(t, schema, change.Version{ResourceId: "thing/a"})
	for about, inventory := range map[string]stub{
		"a stored version": {arrivals: []change.Arrival{{Record: sound, Live: &change.Stored{Version: broken, Schema: schema, Live: true}}}},
		"a record":         {arrivals: []change.Arrival{{Record: broken, Live: &change.Stored{Version: sound, Schema: schema, Live: true}}}},
		"a renamed part":   renamedPart(t, schema, broken),
	} {
		if err := change.Apply(t.Context(), &inventory, change.Unit{Complete: true, Schema: schema}); !errors.Is(err, canon.ErrBadPath) {
			t.Errorf("with %s that cannot be compared, Apply gave %v, want canon.ErrBadPath", about, err)
		}
		if len(inventory.steps) != 0 {
			t.Errorf("with %s that cannot be compared, Apply handed over %d steps, want none", about, len(inventory.steps))
		}
	}
}

// TestContentHash covers change rule 6: the hash covers the document, with its tags,
// its name, its zone, its unread calls and its edges, and leaves out the volatile
// paths and the order of a list that is not declared ordered.
func TestContentHash(t *testing.T) {
	t.Parallel()

	schema := change.Schema{Hash: "v1", Volatile: parsed(t, "Seen"), Ordered: parsed(t, "Command")}
	edge := change.Edge{PropertyPath: "Target", RelationshipType: "References", TargetResourceId: "thing/b"}
	base := func() change.Version {
		return change.Version{
			ResourceId: "thing/a", ResourceName: "a", AvailabilityZone: "z1", Tags: map[string]string{"env": "dev"},
			Properties:    jsontext.Value(`{"Command":["sh","-c"],"Zones":["a","b"],"Seen":1,"Target":"thing/b"}`),
			Relationships: []change.Edge{edge},
		}
	}
	want := hashed(t, schema, base()).ContentHash

	same := map[string]func(*change.Version){
		"a volatile member": func(v *change.Version) {
			v.Properties = jsontext.Value(`{"Command":["sh","-c"],"Zones":["a","b"],"Seen":2,"Target":"thing/b"}`)
		},
		"the order of a plain list": func(v *change.Version) {
			v.Properties = jsontext.Value(`{"Command":["sh","-c"],"Zones":["b","a"],"Seen":1,"Target":"thing/b"}`)
		},
		"the identity columns": func(v *change.Version) {
			v.ResourceId, v.UniqueId, v.CreatedTime, v.RegionId = "thing/z", "u", "t", "r"
		},
		"an empty list of unread": func(v *change.Version) { v.Unread = jsontext.Value(`[]`) },
	}
	for name, edit := range same {
		edited := base()
		edit(&edited)
		if got := hashed(t, schema, edited).ContentHash; got != want {
			t.Errorf("with another value for %s the hash differs, want the same hash", name)
		}
	}

	other := map[string]func(*change.Version){
		"a property": func(v *change.Version) {
			v.Properties = jsontext.Value(`{"Command":["sh","-c"],"Zones":["a","c"],"Seen":1,"Target":"thing/b"}`)
		},
		"the order of an ordered list": func(v *change.Version) {
			v.Properties = jsontext.Value(`{"Command":["-c","sh"],"Zones":["a","b"],"Seen":1,"Target":"thing/b"}`)
		},
		"the name": func(v *change.Version) { v.ResourceName = "b" },
		"the zone": func(v *change.Version) { v.AvailabilityZone = "z2" },
		"a tag":    func(v *change.Version) { v.Tags = map[string]string{"env": "prod"} },
		"an unread call": func(v *change.Version) {
			v.Unread = jsontext.Value(`[{"Code":"AccessDenied","Operation":"GetPolicy"}]`)
		},
		"an edge's target": func(v *change.Version) {
			v.Relationships = []change.Edge{{PropertyPath: "Target", RelationshipType: "References", TargetResourceId: "thing/c"}}
		},
		"no edge": func(v *change.Version) { v.Relationships = nil },
	}
	for name, edit := range other {
		edited := base()
		edit(&edited)
		if got := hashed(t, schema, edited).ContentHash; got == want {
			t.Errorf("with another value for %s the hash is the same, want another hash", name)
		}
	}

	// The property at a volatile path is left out, and the edge it gives is not: a new
	// edge set means a new version.
	atVolatile := func(target string) change.Version {
		return change.Version{Relationships: []change.Edge{{PropertyPath: "Seen", RelationshipType: "References", TargetResourceId: target}}}
	}
	if hashed(t, schema, atVolatile("thing/b")).ContentHash == hashed(t, schema, atVolatile("thing/c")).ContentHash {
		t.Error("with another target for an edge at a volatile path the hash is the same, want another hash")
	}
}

// TestContentHashRefuses covers a version that has no document: properties that
// cannot be stored, and an edge whose property path is no path.
func TestContentHashRefuses(t *testing.T) {
	t.Parallel()

	schema := change.Schema{Hash: "v1"}
	if _, err := schema.ContentHash(change.Version{ResourceId: "thing/a", Properties: jsontext.Value(`{"a":1,"a":2}`)}); !errors.Is(err, canon.ErrNotStorable) {
		t.Errorf("with a member name twice ContentHash gave %v, want canon.ErrNotStorable", err)
	}
	edge := change.Edge{PropertyPath: "Target..Id", RelationshipType: "References", TargetResourceId: "thing/b"}
	if _, err := schema.ContentHash(change.Version{ResourceId: "thing/a", Relationships: []change.Edge{edge}}); !errors.Is(err, canon.ErrBadPath) {
		t.Errorf("with an edge at a path that is no path ContentHash gave %v, want canon.ErrBadPath", err)
	}
	edge = change.Edge{PropertyPath: "Target", RelationshipType: "References", TargetResourceId: "thing/\xff"}
	if _, err := schema.ContentHash(change.Version{ResourceId: "thing/a", Relationships: []change.Edge{edge}}); !errors.Is(err, canon.ErrNotStorable) {
		t.Errorf("with an edge to a target that is not valid UTF-8 ContentHash gave %v, want canon.ErrNotStorable", err)
	}
}

// TestGeneratedDiffs is the generated diff test of the design's section "Testing",
// with no store: the diff the rules log, applied to the old document, gives the new
// one.
func TestGeneratedDiffs(t *testing.T) {
	t.Parallel()

	changetest.RunGenerated(t, changetest.NewMemory())
}
