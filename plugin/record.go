package plugin

import (
	"encoding/json"
	"errors"
)

// MaxRecordBytes caps one record on every transport. 16 MiB is a candidate value that
// the project owner has not confirmed: docs/architecture.md lists it under Open
// questions.
const MaxRecordBytes = 16 << 20

// The closed set of errors a provider reports. The comment on each names its code in the
// contract.
var (
	// ErrAccessDenied has the code AccessDenied.
	ErrAccessDenied = errors.New("access denied")

	// ErrNotEnabled has the code NotEnabled.
	ErrNotEnabled = errors.New("service or region not enabled")

	// ErrUnsupported has the code Unsupported.
	ErrUnsupported = errors.New("not supported in this scope")

	// ErrCredentialsExpired has the code CredentialsExpired.
	ErrCredentialsExpired = errors.New("credentials expired")

	// ErrThrottled has the code Throttled. It means that the provider SDK's own retries
	// ran out.
	ErrThrottled = errors.New("throttled")

	// ErrUnavailable has the code Unavailable. It means a fault of the provider or the
	// network.
	ErrUnavailable = errors.New("provider unavailable")

	// ErrRecordTooLarge has the code RecordTooLarge. It means a record over
	// MaxRecordBytes.
	ErrRecordTooLarge = errors.New("record too large")
)

// Record is what a scan unit yields: a Resource, a Quota or, last in a stream, a
// Complete.
type Record interface{ record() }

// Complete is the claim that a unit's listing was whole. A plugin's runtime yields it
// last, and only when every list call returned its last page and no response said it was
// partial.
type Complete struct{}

func (Complete) record() {}

// Resource is one resource as its provider describes it.
type Resource struct {
	// ResourceId is the provider's fully qualified ID, such as an ARN, an ARM ID or a
	// full resource name. Where the provider issues none it is a derived ID.
	ResourceId string `json:"ResourceId,omitempty"`

	// ResourceName is the resource's name for a reader.
	ResourceName string `json:"ResourceName,omitempty"`

	// ResourceType is the provider's API-native type name.
	ResourceType string `json:"ResourceType,omitempty"`

	// SubAccountId is the Sub Account the resource is in.
	SubAccountId string `json:"SubAccountId,omitempty"`

	// RegionId is the Region the resource is in.
	RegionId string `json:"RegionId,omitempty"`

	// AvailabilityZone is the zone the resource is in.
	AvailabilityZone string `json:"AvailabilityZone,omitempty"`

	// Tags are the resource's tags.
	Tags map[string]string `json:"Tags,omitempty"`

	// CreatedTime is the creation time as the provider reports it. It decides a
	// replacement only when UniqueId is empty.
	CreatedTime string `json:"CreatedTime,omitempty"`

	// UniqueId is the provider's own immutable ID, when it issues one.
	UniqueId string `json:"UniqueId,omitempty"`

	// ParentResourceId is the parent's ResourceId when the collector lists this
	// resource under a parent, and empty otherwise.
	ParentResourceId string `json:"ParentResourceId,omitempty"`

	// ManagedBy is empty for the account's own resource, "ServiceProvider" for a
	// provider-owned item in use and "OtherAccount" for another customer's.
	ManagedBy string `json:"ManagedBy,omitempty"`

	// OwnerAccountId is the owning account, only when that is another account's ID. The
	// raw owner stays in Properties.
	OwnerAccountId string `json:"OwnerAccountId,omitempty"`

	// OwnerAccountName is that account's name in the provider's list of known accounts.
	// It is empty when the list has none.
	OwnerAccountName string `json:"OwnerAccountName,omitempty"`

	// KeepIfReferenced marks a provider-owned item that no list filter vouches for. The
	// core drops it at the end of a scan unless a stored reference points to it.
	KeepIfReferenced bool `json:"KeepIfReferenced,omitempty"`

	// Properties is the provider's own description as JSON: unredacted, with each list
	// as the provider returned it.
	Properties json.RawMessage `json:"Properties,omitempty"`

	// Relationships are the edges this description carries.
	Relationships []Relationship `json:"Relationships,omitempty"`

	// Unread lists the calls that could not read this resource. It is nil when all
	// could.
	Unread []Unread `json:"Unread,omitempty"`
}

func (Resource) record() {}

// Relationship is one edge from a resource to another. It belongs to the resource
// version it arrives with.
type Relationship struct {
	// RelationshipType is "References" for every edge, for now.
	RelationshipType string `json:"RelationshipType,omitempty"`

	// PropertyPath is the property that holds the reference. A list step is [*], never
	// an index.
	PropertyPath string `json:"PropertyPath,omitempty"`

	// TargetResourceId is the fully qualified ResourceId the edge points to. Where the
	// provider gives only the target's unique ID, as vpc-1, it is that ID: the core finds
	// the resource with it, in the same Region, when it reads the edge.
	TargetResourceId string `json:"TargetResourceId,omitempty"`
}

// Unread is a call about one resource that was denied or found nothing. What it would
// have returned is absent from the record.
type Unread struct {
	// Operation is the call, as in "GetBucketPolicy".
	Operation string `json:"Operation,omitempty"`

	// Code is "AccessDenied" or "NotFound".
	Code string `json:"Code,omitempty"`
}

// Quota is one limit of a service, with the usage where the provider reports it.
type Quota struct {
	// QuotaId is the provider's ID of the quota.
	QuotaId string `json:"QuotaId,omitempty"`

	// QuotaName is its name for a reader.
	QuotaName string `json:"QuotaName,omitempty"`

	// ApiService is the API namespace the quota belongs to.
	ApiService string `json:"ApiService,omitempty"`

	// SubAccountId is the Sub Account the quota applies to.
	SubAccountId string `json:"SubAccountId,omitempty"`

	// RegionId is the Region the quota applies to.
	RegionId string `json:"RegionId,omitempty"`

	// QuotaLimit is the limit. The name is not Limit because SQL reserves that word, and
	// field names are column IDs.
	QuotaLimit float64 `json:"QuotaLimit,omitempty"`

	// QuotaUsage is the usage. It is nil when the provider does not report usage.
	QuotaUsage *float64 `json:"QuotaUsage,omitempty"`

	// QuotaUnit is the unit of the limit and the usage.
	QuotaUnit string `json:"QuotaUnit,omitempty"`

	// Adjustable reports whether the provider lets the limit be raised.
	Adjustable bool `json:"Adjustable,omitempty"`
}

func (Quota) record() {}
