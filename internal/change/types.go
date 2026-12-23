package change

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"iter"

	"github.com/icearp/disco/internal/canon"
)

// Type is the type of a change, as the change log's ChangeType holds it.
type Type string

// The change types of the design's change rules.
const (
	// Discovered is a new resource in a unit that has not completed before.
	Discovered Type = "Discovered"

	// Created is a new resource in a unit that has completed before.
	Created Type = "Created"

	// Modified is a resource whose content hash changed.
	Modified Type = "Modified"

	// Deleted is a resource that a complete unit did not send.
	Deleted Type = "Deleted"

	// Replaced is a resource created again under the ResourceId it had.
	Replaced Type = "Replaced"

	// Renamed is a resource whose ResourceId changed in the place it was in.
	Renamed Type = "Renamed"

	// Moved is a resource whose ResourceId changed with its Sub Account, Region or
	// parent.
	Moved Type = "Moved"

	// Rebaselined is a resource whose collector schema changed, and nothing that both
	// schemas emit.
	Rebaselined Type = "Rebaselined"
)

// Change is one entry of the change log, as far as the rules decide it.
type Change struct {
	ChangeType Type   `json:"ChangeType"`
	ResourceId string `json:"ResourceId"`

	// PreviousResourceId is the ResourceId before a Renamed or Moved change.
	PreviousResourceId string `json:"PreviousResourceId,omitzero"`

	// Diff holds the entries of a Modified change.
	Diff []canon.Entry `json:"Diff,omitzero"`
}

// Edge is one edge of a resource version.
type Edge struct {
	PropertyPath     string `json:"PropertyPath"`
	RelationshipType string `json:"RelationshipType"`
	TargetResourceId string `json:"TargetResourceId"`
}

// Version is one resource as a unit sent it, or as the inventory holds its current
// version.
type Version struct {
	ResourceId       string `json:"ResourceId"`
	ResourceType     string `json:"ResourceType"`
	SubAccountId     string `json:"SubAccountId"`
	RegionId         string `json:"RegionId,omitzero"`
	ParentResourceId string `json:"ParentResourceId,omitzero"`
	UniqueId         string `json:"UniqueId,omitzero"`
	CreatedTime      string `json:"CreatedTime,omitzero"`

	ResourceName     string            `json:"ResourceName,omitzero"`
	AvailabilityZone string            `json:"AvailabilityZone,omitzero"`
	Tags             map[string]string `json:"Tags,omitzero"`

	// Properties is the provider's description, as a JSON object.
	Properties    jsontext.Value `json:"Properties,omitzero"`
	Relationships []Edge         `json:"Relationships,omitzero"`

	// Unread is the JSON list of the calls that could not read the resource.
	Unread jsontext.Value `json:"Unread,omitzero"`

	// ContentHash is the content hash of the version under the schema it was made
	// with, as Schema.ContentHash gives it.
	ContentHash [sha256.Size]byte `json:"-"`
}

// Schema is what a collector declares about the documents it sends. Its paths start
// inside Properties.
type Schema struct {
	// Hash is the collector's fingerprint of the lists below.
	Hash string

	Fields     []canon.Path
	Volatile   []canon.Path
	Secret     []canon.Path
	Ordered    []canon.Path
	References []canon.Path
}

// Unit is what the rules need to know of one finished scan unit.
type Unit struct {
	// Complete says that the unit's outcome is Complete. Only then is a resource that
	// the unit did not send read as gone.
	Complete bool

	// CompletedBefore says that the same unit has been Complete in an earlier scan.
	CompletedBefore bool

	// Schema is the schema of the unit's collector in this scan.
	Schema Schema

	// Replacement says, for each resource type of the collector, what shows that a
	// resource was replaced: "UniqueId", "CreatedTime" or "None".
	Replacement map[string]string
}

// Stored is a resource of the inventory with its current version.
type Stored struct {
	Version

	// Schema is the schema the version was made with.
	Schema Schema

	// Live says that the resource exists as far as the inventory knows.
	Live bool

	// Row names the resource to the inventory that returned it. A ResourceId does not
	// name one: two resources may have had the same ResourceId, even within one scan.
	// The rules hand Row back in a step and read nothing from it.
	Row int64
}

// Arrival is one record that a unit sent, with the live resource that has its
// ResourceId when there is one.
type Arrival struct {
	Record Version
	Live   *Stored
}

// Action is what a step asks the inventory to do.
type Action string

// The actions of a step.
const (
	// Add is for a record whose ResourceId no live resource has. The record gets a row
	// of its own, and a change of the step's type: Discovered or Created.
	Add Action = "Add"

	// Keep is for a record that arrived as its current version has it. The inventory
	// refreshes the stored copy, whose volatile members may differ, and logs nothing.
	Keep Action = "Keep"

	// Revise is for a record that arrived with other content. The current version is
	// closed, and the record becomes the new one, with a change of the step's type:
	// Modified, with the step's diff, or Rebaselined.
	Revise Action = "Revise"

	// Replace is for a record of a resource that was created again under its
	// ResourceId. The live row is closed, and the record gets a row of its own and a
	// Replaced change. The step names no change type.
	Replace Action = "Replace"

	// Remove is for a live resource that is gone, named by From. Its row is closed,
	// with a Deleted change. The step names no change type.
	Remove Action = "Remove"

	// Follow says that the resource in the row FromRow, whose ResourceId is From,
	// became the resource To, which the inventory already holds. The row is closed if
	// it is live, and To is linked to it. The Deleted change of that row and the
	// Discovered or Created change of To, where this scan logged them, give way to one
	// change of the step's type, Renamed or Moved, that holds both ResourceIds. A
	// diff, when the step has one, is a Modified change of To after it.
	Follow Action = "Follow"
)

// Step is one thing the rules ask the inventory to do.
type Step struct {
	Action Action

	// Record is the record that arrived, for Add, Keep, Revise and Replace.
	Record Version

	// From and To are ResourceIds, for Remove and Follow.
	From string
	To   string

	// FromRow is, for Follow, the Row of the resource that From names. Another
	// resource may live under that ResourceId by now.
	FromRow int64

	// ChangeType is the type of the change to log, for Add, Revise and Follow.
	ChangeType Type
	Diff       []canon.Entry
}

// Inventory is what the rules read of the inventory while they work on one finished
// unit of one scan, and where they hand their steps. A store implements it inside the
// unit's one transaction.
type Inventory interface {
	// Arrivals yields each record the unit sent, once for each ResourceId.
	Arrivals(ctx context.Context) iter.Seq2[Arrival, error]

	// Missing yields each live resource of the unit's resource types and scope that
	// the unit did not send.
	Missing(ctx context.Context) iter.Seq2[Stored, error]

	// NewOrGone returns the resources of a type and a unique ID that this scan made
	// new or gone: the live ones that have a Discovered or Created change of this
	// scan, and the closed ones that have a Deleted change of this scan. The change is
	// that of the resource itself, and not of another one with its ResourceId.
	NewOrGone(ctx context.Context, resourceType, uniqueId string) ([]Stored, error)

	// Logged returns the changes this scan has logged for a ResourceId. A Renamed or
	// Moved change is one for the new ResourceId.
	Logged(ctx context.Context, resourceId string) ([]Change, error)

	// Apply carries out one step.
	Apply(ctx context.Context, step Step) error
}
