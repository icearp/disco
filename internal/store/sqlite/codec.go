package sqlite

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"time"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
)

// timeText returns a time as the database holds it: UTC, ISO 8601, to the second.
func timeText(at time.Time) string { return at.UTC().Format(time.RFC3339) }

// readTime reads a time of the database. An absent time is the zero time.
func readTime(text string) (time.Time, error) {
	if text == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}, fmt.Errorf("read the time %q of the database: %w", text, err)
	}
	return at, nil
}

// jsonText writes a value as JSON text.
func jsonText(value any) (string, error) {
	text, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return "", fmt.Errorf("write JSON for the database: %w", err)
	}
	return string(text), nil
}

// versionRow receives the columns of one version of a resource, staged or stored, in
// the order in which stagedColumns and storedColumns name them.
type versionRow struct {
	version    change.Version
	tags       string
	properties string
	edges      string
	unread     string
	hash       []byte
}

func (r *versionRow) columns() []any {
	v := &r.version
	return []any{
		&v.ResourceId, &v.ResourceType, &v.SubAccountId, &v.RegionId, &v.ParentResourceId, &v.UniqueId, &v.CreatedTime,
		&v.ResourceName, &v.AvailabilityZone, &r.tags, &r.properties, &r.edges, &r.unread, &r.hash,
	}
}

// decoded returns the version the row holds.
func (r *versionRow) decoded() (change.Version, error) {
	version := r.version
	if r.tags != "" {
		if err := json.Unmarshal([]byte(r.tags), &version.Tags); err != nil {
			return change.Version{}, fmt.Errorf("read the tags of %s: %w", version.ResourceId, err)
		}
	}
	if err := json.Unmarshal([]byte(r.edges), &version.Relationships); err != nil {
		return change.Version{}, fmt.Errorf("read the edges of %s: %w", version.ResourceId, err)
	}
	if len(version.Relationships) == 0 {
		version.Relationships = nil
	}
	version.Properties = jsontext.Value(r.properties)
	if r.unread != "" {
		version.Unread = jsontext.Value(r.unread)
	}
	if copy(version.ContentHash[:], r.hash) != len(version.ContentHash) {
		return change.Version{}, fmt.Errorf("read the content hash of %s: it has %d bytes", version.ResourceId, len(r.hash))
	}
	return version, nil
}

// pathTexts returns paths as the texts a schema row holds.
func pathTexts(paths []canon.Path) []string {
	texts := make([]string, 0, len(paths))
	for _, path := range paths {
		texts = append(texts, path.String())
	}
	return texts
}

// readPaths reads the JSON list of paths of a schema row.
func readPaths(list string) ([]canon.Path, error) {
	var texts []string
	if err := json.Unmarshal([]byte(list), &texts); err != nil {
		return nil, fmt.Errorf("read the paths of a collector schema: %w", err)
	}
	paths := make([]canon.Path, 0, len(texts))
	for _, text := range texts {
		path, err := canon.ParsePath(text)
		if err != nil {
			return nil, fmt.Errorf("read the paths of a collector schema: %w", err)
		}
		paths = append(paths, path)
	}
	return paths, nil
}
