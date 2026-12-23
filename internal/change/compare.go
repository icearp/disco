package change

import (
	"bytes"
	"crypto/sha256"
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/icearp/disco/internal/canon"
)

// ContentHash returns the content hash of a version under the schema: SHA-256 over the
// hash form of its document, which leaves out the schema's volatile paths and sorts
// every list but the ones the schema declares ordered.
func (s Schema) ContentHash(v Version) ([sha256.Size]byte, error) {
	form, err := view{ignored: s.Volatile, ordered: s.Ordered}.hashForm(v)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return canon.ContentHash(form), nil
}

// view is how two versions are looked at when they are compared: without the ignored
// paths, with only the ordered lists compared as sequences, and, where two schemas
// differ, without what only one of them emits. The paths start inside Properties.
type view struct {
	ignored []canon.Path
	ordered []canon.Path

	// oneSchemas holds the paths to remove so that no field is left that only one of
	// two schemas emits. An edge at such a path is left out too.
	oneSchemas []canon.Path

	// oneSchemasReferences holds the reference paths that only one of two schemas has.
	// An edge at one of them is left out.
	oneSchemasReferences []canon.Path
}

// hashForm returns the hash form of a version's document under the view.
func (w view) hashForm(v Version) (jsontext.Value, error) {
	edges, err := w.edges(v.Relationships)
	if err != nil {
		return nil, fmt.Errorf("the edges of %s: %w", v.ResourceId, err)
	}
	document := canon.Document{
		ResourceName: v.ResourceName, AvailabilityZone: v.AvailabilityZone, Tags: v.Tags,
		Properties: v.Properties, Relationships: edges, Unread: v.Unread,
	}
	stored, err := document.Stored()
	if err != nil {
		return nil, fmt.Errorf("the document of %s: %w", v.ResourceId, err)
	}
	form, err := canon.HashForm(stored, inProperties(slices.Concat(w.ignored, w.oneSchemas)), inProperties(w.ordered))
	if err != nil {
		return nil, fmt.Errorf("the hash form of %s: %w", v.ResourceId, err)
	}
	return form, nil
}

// edges returns a version's edges as a JSON list, without those the view leaves out.
// The encoder refuses text that is not valid UTF-8, as the stored form does for every
// other text of the document.
func (w view) edges(edges []Edge) (jsontext.Value, error) {
	var written bytes.Buffer
	encoder := jsontext.NewEncoder(&written)
	tokens := []jsontext.Token{jsontext.BeginArray}
	for _, edge := range edges {
		at, err := canon.ParsePath(edge.PropertyPath)
		if err != nil {
			return nil, fmt.Errorf("the property path of an edge: %w", err)
		}
		if has(w.oneSchemasReferences, at) || slices.ContainsFunc(w.oneSchemas, func(removed canon.Path) bool { return removed.Covers(at) }) {
			continue
		}
		tokens = append(tokens,
			jsontext.BeginObject,
			jsontext.String("PropertyPath"), jsontext.String(edge.PropertyPath),
			jsontext.String("RelationshipType"), jsontext.String(edge.RelationshipType),
			jsontext.String("TargetResourceId"), jsontext.String(edge.TargetResourceId),
			jsontext.EndObject)
	}
	for _, token := range append(tokens, jsontext.EndArray) {
		if err := encoder.WriteToken(token); err != nil {
			return nil, fmt.Errorf("%w: %w", canon.ErrNotStorable, err)
		}
	}
	return written.Bytes(), nil
}

func inProperties(paths []canon.Path) []canon.Path {
	inside := make([]canon.Path, 0, len(paths))
	for _, path := range paths {
		inside = append(inside, path.Inside("Properties"))
	}
	return inside
}

// compare says how a record differs from the stored version of its resource, where the
// record was made under the given schema. It returns no type when the two have the
// same content, Modified with the diff when they differ, and Rebaselined when the two
// schemas differ and nothing that both emit does.
func compare(old Stored, record Version, schema Schema) (Type, []canon.Entry, error) {
	if old.Schema.Hash == schema.Hash && old.ContentHash == record.ContentHash {
		return "", nil, nil
	}
	shared := view{ignored: schema.Volatile, ordered: schema.Ordered}
	if old.Schema.Hash != schema.Hash {
		shared = sharedBy(old.Schema, schema)
	}
	before, err := shared.hashForm(old.Version)
	if err != nil {
		return "", nil, err
	}
	after, err := shared.hashForm(record)
	if err != nil {
		return "", nil, err
	}
	diff, err := canon.Diff(before, after, inProperties(shared.ordered))
	if err != nil {
		return "", nil, fmt.Errorf("compare the versions of %s: %w", record.ResourceId, err)
	}
	if len(diff) == 0 && old.Schema.Hash != schema.Hash {
		return Rebaselined, nil, nil
	}
	return Modified, diff, nil
}

// sharedBy returns the view under which change rule 8 compares two versions that were
// made with different schemas: only on the fields both schemas emit, without a path
// that either declares volatile or secret, with a list as a sequence only where both
// declare it ordered, and without the edges of a reference path that only one of them
// has. The marker at a secret path depends on the lists of the schema, and the value it
// stands for is gone, so the two markers of one unchanged secret may differ.
func sharedBy(a, b Schema) view {
	return view{
		ignored:              slices.Concat(a.Volatile, b.Volatile, a.Secret, b.Secret),
		ordered:              slices.DeleteFunc(slices.Clone(a.Ordered), func(path canon.Path) bool { return !has(b.Ordered, path) }),
		oneSchemas:           slices.Concat(onlyIn(a.Fields, b.Fields), onlyIn(b.Fields, a.Fields)),
		oneSchemasReferences: slices.Concat(without(a.References, b.References), without(b.References, a.References)),
	}
}

// onlyIn returns what to remove from a document so that no field is left that mine
// emits and theirs does not. Both emit a field only when both list the same path. For
// any other field of mine it is the shortest path above the field that holds no field
// of theirs: with the field alone removed, an object that only held that field would
// stay behind, empty, and differ from a document that never had it. A field of mine
// that holds fields of theirs has no such path and is removed itself, with them.
func onlyIn(mine, theirs []canon.Path) []canon.Path {
	var removed []canon.Path
	for _, field := range without(mine, theirs) {
		remove := field
		for above := range field.Prefixes() {
			if !slices.ContainsFunc(theirs, above.Covers) {
				remove = above
				break
			}
		}
		removed = append(removed, remove)
	}
	return removed
}

// without returns the paths of mine that theirs does not hold.
func without(mine, theirs []canon.Path) []canon.Path {
	return slices.DeleteFunc(slices.Clone(mine), func(path canon.Path) bool { return has(theirs, path) })
}

func has(paths []canon.Path, path canon.Path) bool {
	return slices.ContainsFunc(paths, func(other canon.Path) bool { return other.String() == path.String() })
}
