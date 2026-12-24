package engine

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// ErrOtherSubAccount is the error of a record whose Sub Account is not its unit's: it
// names another, or none. A scan holds the lock of its unit's Sub Account only, so it
// may not write that record. A unit that sends one ends as a unit does whose record
// cannot be put in stored form.
var ErrOtherSubAccount = errors.New("the record's Sub Account is not its unit's")

// schemaOf returns what a collector declares about its documents, with its paths
// parsed and checked: it fails with canon.ErrBadPath for text that is no path, and for
// a volatile, a secret or an ordered path that names one element of a list. The
// contract has no member for a collector's reference paths, so the schema has none.
func schemaOf(collector plugin.Collector) (change.Schema, error) {
	schema := change.Schema{Hash: collector.SchemaHash}
	lists := []struct {
		name  string
		texts []string
		into  *[]canon.Path
	}{
		{"Fields", collector.Fields, &schema.Fields},
		{"Volatile", collector.Volatile, &schema.Volatile},
		{"SecretPaths", collector.SecretPaths, &schema.Secret},
		{"Ordered", collector.Ordered, &schema.Ordered},
	}
	for _, list := range lists {
		for _, text := range list.texts {
			path, err := canon.ParsePath(text)
			if err != nil {
				return change.Schema{}, fmt.Errorf("the collector %s, a path in %s: %w", collector.CollectorId, list.name, err)
			}
			*list.into = append(*list.into, path)
		}
	}
	// Neither the hash form nor a redactor takes a path that names one element, whatever
	// the document, and the hash form's check serves for both. An empty document shows
	// it before a record is read, so that the fault is the catalog's and no record's.
	if _, err := canon.HashForm(jsontext.Value("{}"), slices.Concat(schema.Volatile, schema.Secret), schema.Ordered); err != nil {
		return change.Schema{}, fmt.Errorf("the collector %s: %w", collector.CollectorId, err)
	}
	return schema, nil
}

// storedRecord returns a resource as the store takes it: its properties and its unread
// calls in stored form, its secrets replaced by redactor, and its content hash, over what
// is left, under the unit's schema. It fails with
// canon.ErrNotStorable for a resource that cannot be put in stored form, an edge whose
// path is no path among them, with
// ErrOtherSubAccount for one of another Sub Account than the unit's, and with
// ErrNotStoredYet for one marked KeepIfReferenced.
func storedRecord(resource plugin.Resource, unit store.Unit, redactor Redactor) (store.Record, error) {
	if resource.SubAccountId != unit.SubAccountId {
		return store.Record{}, ErrOtherSubAccount
	}
	if resource.KeepIfReferenced {
		return store.Record{}, ErrNotStoredYet
	}
	// The document has only the two members that are stored as JSON text. The content
	// hash below covers the name, the zone and the tags, and refuses what cannot be
	// stored of them.
	document := canon.Document{Properties: resource.Properties}
	if len(resource.Unread) > 0 {
		unread, err := json.Marshal(resource.Unread)
		if err != nil {
			return store.Record{}, fmt.Errorf("%w: Unread: %w", canon.ErrNotStorable, err)
		}
		document.Unread = unread
	}
	whole, err := document.Stored()
	if err != nil {
		return store.Record{}, err //nolint:wrapcheck // canon.ErrNotStorable for the properties or the unread calls
	}
	parts, err := members(whole, "Properties", "Unread")
	if err != nil {
		return store.Record{}, fmt.Errorf("%w: read the stored form back: %w", canon.ErrNotStorable, err)
	}
	version := change.Version{
		ResourceId: resource.ResourceId, ResourceType: resource.ResourceType,
		SubAccountId: resource.SubAccountId, RegionId: resource.RegionId,
		ParentResourceId: resource.ParentResourceId, UniqueId: resource.UniqueId, CreatedTime: resource.CreatedTime,
		ResourceName: resource.ResourceName, AvailabilityZone: resource.AvailabilityZone, Tags: resource.Tags,
		Properties: parts["Properties"], Unread: parts["Unread"],
	}
	for _, edge := range resource.Relationships {
		version.Relationships = append(version.Relationships, change.Edge{
			PropertyPath: edge.PropertyPath, RelationshipType: edge.RelationshipType, TargetResourceId: edge.TargetResourceId,
		})
	}
	version, err = Redacted(version, unit.Schema, redactor)
	if errors.Is(err, canon.ErrBadPath) {
		// schemaOf checked the schema's paths, so the path that is none is an edge's.
		return store.Record{}, fmt.Errorf("%w: an edge: %w", canon.ErrNotStorable, err)
	}
	if err != nil {
		return store.Record{}, err
	}
	return store.Record{
		Version: version, ManagedBy: resource.ManagedBy,
		OwnerAccountId: resource.OwnerAccountId, OwnerAccountName: resource.OwnerAccountName,
	}, nil
}

// Redacted returns a version whose properties are in stored form with its secrets
// replaced by redactor, and with the content hash of what is left under the schema. It
// fails with canon.ErrNotStorable for properties that it cannot read, and as
// [change.Schema.ContentHash] does.
func Redacted(version change.Version, schema change.Schema, redactor Redactor) (change.Version, error) {
	properties, err := redactor.Properties(version.Properties, redact.Paths{Secret: schema.Secret, Volatile: schema.Volatile, Ordered: schema.Ordered})
	if err != nil {
		return change.Version{}, fmt.Errorf("%w: redact the properties: %w", canon.ErrNotStorable, err)
	}
	version.Properties, version.Tags = properties, redactor.Tags(version.Tags)
	version.ContentHash, err = schema.ContentHash(version)
	return version, err //nolint:wrapcheck // the callers say which version, and what the error is
}

// members returns the values of the named members of a JSON object. A member that the
// object lacks has no entry.
func members(object jsontext.Value, names ...string) (map[string]jsontext.Value, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(object))
	if _, err := decoder.ReadToken(); err != nil {
		return nil, fmt.Errorf("the start of the object: %w", err)
	}
	found := make(map[string]jsontext.Value, len(names))
	for decoder.PeekKind() != '}' {
		token, err := decoder.ReadToken()
		if err != nil {
			return nil, fmt.Errorf("a member's name: %w", err)
		}
		// The decoder's next read makes the token void, so its text is taken first.
		name := token.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return nil, fmt.Errorf("the member %s: %w", name, err)
		}
		if slices.Contains(names, name) {
			found[name] = value.Clone()
		}
	}
	return found, nil
}
