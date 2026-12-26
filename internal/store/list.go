package store

import (
	"encoding/json/jsontext"
	"time"

	"github.com/icearp/disco/internal/change"
)

// List is what the store holds for a filter, with the columns of one of the views that
// the design calls the stable surface.
type List struct {
	// Columns are the names of the view's columns, in its order.
	Columns []string
	Rows    []Row
}

// Row is one row of a List. It is written as a JSON object that has the columns as its
// members, in their order.
type Row struct {
	// Columns are those of the list, and Values are as many.
	Columns []string
	Values  []jsontext.Value
}

// Value returns the value in a column, and JSON's null for a column that the row does not
// have.
func (r Row) Value(column string) jsontext.Value {
	for at, name := range r.Columns {
		if name == column {
			return r.Values[at]
		}
	}
	return jsontext.Value("null")
}

// MarshalJSONTo writes the row as a JSON object.
func (r Row) MarshalJSONTo(to *jsontext.Encoder) error {
	if err := to.WriteToken(jsontext.BeginObject); err != nil {
		return err //nolint:wrapcheck // the encoder says where it stopped
	}
	for at, name := range r.Columns {
		if err := to.WriteToken(jsontext.String(name)); err != nil {
			return err //nolint:wrapcheck // the encoder says where it stopped
		}
		if err := to.WriteValue(r.Values[at]); err != nil {
			return err //nolint:wrapcheck // the encoder says where it stopped
		}
	}
	return to.WriteToken(jsontext.EndObject) //nolint:wrapcheck // the encoder says where it stopped
}

// Tag is a tag of a resource.
type Tag struct{ Key, Value string }

// ResourceFilter says which resources to list. A field that is empty leaves none out.
type ResourceFilter struct {
	SubAccountId string
	RegionId     string

	// ResourceType is compared without regard to letter case.
	ResourceType string

	// Tags are those that a resource must have, each of them.
	Tags []Tag
}

// QuotaFilter says which quotas to list.
type QuotaFilter struct {
	// MinUtilization leaves out the quotas of whose limit less than this many percent is
	// used, and those that have no usage. It is nil to leave none out.
	MinUtilization *float64
}

// ChangeFilter says which changes to list.
type ChangeFilter struct {
	// AfterScanId leaves out the changes of this scan and of those before it.
	AfterScanId int64

	// FoundFrom leaves out the changes whose period ended before it. The zero time
	// leaves none out.
	FoundFrom time.Time

	// Types are the types to list. No type lists nothing.
	Types []change.Type
}
