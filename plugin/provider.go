package plugin

import (
	"context"
	"iter"
)

// Provider is what a provider plugin implements. A transport carries its methods between
// the plugin's process and the core.
type Provider interface {
	// Descriptor returns what this build of the plugin is and can collect. It is the
	// same on every call and needs no credentials.
	Descriptor() Descriptor

	// Open resolves the identity for one scan. The keys of opts are the names of the
	// descriptor's Options. The caller closes the Session it gets.
	Open(ctx context.Context, opts map[string]string) (Session, error)
}

// Descriptor says what one build of a plugin is and what it can collect.
type Descriptor struct {
	// Key names the plugin: "aws" for the plugin that installs as disco-aws.
	Key string `json:"Key,omitempty"`

	// ServiceProviderName is spelled as the provider's own FOCUS export spells it.
	ServiceProviderName string `json:"ServiceProviderName,omitempty"`

	// ContractVersion is the version of the contract this build speaks, as MAJOR.MINOR.
	// The core runs a plugin only when the major number equals its own.
	ContractVersion string `json:"ContractVersion,omitempty"`

	// Options are the provider's own flags of a scan, such as a profile or a tenant.
	Options []Option `json:"Options,omitempty"`

	// Collectors is the catalog: everything this build can collect.
	Collectors []Collector `json:"Collectors,omitempty"`

	// Transports names the wire transports this build speaks. "jsonl" is always among
	// them.
	Transports []string `json:"Transports,omitempty"`

	// Policies is the read-only policy that a scan of the whole catalog needs. Each
	// element is a finished document in the provider's own form, within the provider's
	// limit on its size. A scan needs all of them.
	Policies []string `json:"Policies,omitempty"`

	// Coverage compares the catalog with a published list of the provider's resource
	// types. It is nil where the plugin has no such list.
	Coverage *Coverage `json:"Coverage,omitempty"`
}

// Coverage compares a catalog with a published list of the provider's resource types.
type Coverage struct {
	// List names the list, with its date or version.
	List string `json:"List,omitempty"`

	// Types are the resource types of the list.
	Types []string `json:"Types,omitempty"`

	// FoundIn says, for a type of the list that the catalog does not name, which type of
	// the catalog has it: as a part of its resources, or under another name. Where several
	// types have it, it names one of them.
	FoundIn map[string]string `json:"FoundIn,omitempty"`

	// Gaps says why a type of the list is not collected, where that is known.
	Gaps map[string]string `json:"Gaps,omitempty"`

	// Hints is how many hand-written exceptions the collectors were generated with.
	Hints int32 `json:"Hints,omitempty"`

	// LeftOut are the read operations that the plugin never calls, because their answer
	// holds a secret or because they change the account.
	LeftOut []string `json:"LeftOut,omitempty"`
}

// Option is one provider flag of a scan.
type Option struct {
	// Name is the flag's name without its dashes: "profile" becomes --profile.
	Name string `json:"Name,omitempty"`

	// Help is the flag's line of help.
	Help string `json:"Help,omitempty"`

	// Identity marks a flag that selects the identity. Repeating such a flag runs one
	// scan per value.
	Identity bool `json:"Identity,omitempty"`
}

// Collector is one entry of a plugin's catalog. It reads one or more resource types and
// vouches for their completeness. One with no resource type reads quotas, and vouches for
// all quotas of its scope. A catalog has at most one such entry of each Level.
type Collector struct {
	// CollectorId names the collector, as in "aws.ec2.instance".
	CollectorId string `json:"CollectorId,omitempty"`

	// ApiService is the API namespace the collector calls, as in "ec2".
	ApiService string `json:"ApiService,omitempty"`

	// ServiceName is the service title in the provider's API model.
	ServiceName string `json:"ServiceName,omitempty"`

	// ResourceTypes are the types whose completeness this collector vouches for.
	ResourceTypes []string `json:"ResourceTypes,omitempty"`

	// Replacement says, per resource type, what shows that a resource was replaced:
	// "UniqueId", "CreatedTime" or "None".
	Replacement map[string]string `json:"Replacement,omitempty"`

	// Level is the scope the collector runs once in.
	Level Level `json:"Level,omitempty"`

	// Permissions are the read-only actions the collector calls.
	Permissions []string `json:"Permissions,omitempty"`

	// RunsAfter holds the CollectorIds whose units must finish before this collector's.
	// The core orders the units. A unit is complete only when each unit it runs after
	// was.
	RunsAfter []string `json:"RunsAfter,omitempty"`

	// Parents holds the entries of RunsAfter that this collector lists its resources
	// under. The others only name what it reads by ID. A unit whose parents gave it
	// nothing to list under is not run when one of them was not complete.
	Parents []string `json:"Parents,omitempty"`

	// Fields, Volatile, SecretPaths, Ordered and References are lists of paths in the
	// grammar of the design's section "Canonical form, paths and diffs". Each path
	// starts inside Properties.

	// Fields holds every path this collector can emit.
	Fields []string `json:"Fields,omitempty"`

	// Volatile holds the paths left out of the content hash.
	Volatile []string `json:"Volatile,omitempty"`

	// SecretPaths holds the paths that always hold a secret.
	SecretPaths []string `json:"SecretPaths,omitempty"`

	// Ordered holds the lists whose order is content. The core sorts every other list
	// for the hash.
	Ordered []string `json:"Ordered,omitempty"`

	// References holds the paths whose value names another resource. A resource's edges
	// come from them, and from every value that is a full ResourceId.
	References []string `json:"References,omitempty"`

	// SchemaHash is a fingerprint of the five lists of paths.
	SchemaHash string `json:"SchemaHash,omitempty"`
}

// Level is the scope a collector runs once in.
type Level string

// The levels a collector can have.
const (
	PerSubAccount Level = "PerSubAccount"
	PerRegion     Level = "PerRegion"
)

// Session is one resolved identity and what a scan can reach with it.
type Session interface {
	// Identity returns who the provider SDK's default credential chain resolved to.
	Identity() Identity

	// Partitions lists the provider's partitions.
	Partitions(ctx context.Context) ([]Partition, error)

	// SubAccounts lists the Sub Accounts of one partition.
	SubAccounts(ctx context.Context, p Partition) ([]SubAccount, error)

	// Regions lists the Regions of one Sub Account.
	Regions(ctx context.Context, a SubAccount) ([]Region, error)

	// CheckPermissions asks the provider which permissions of a scan of the whole catalog
	// the identity lacks in one Sub Account. Each permission of such a scan is one that the
	// provider says the identity has, or is in Missing or in Unknown. The error is
	// ErrUnsupported where the provider has no such question.
	CheckPermissions(ctx context.Context, a SubAccount) (PermissionCheck, error)

	// Collect runs one scan unit and yields its records in order. The last record of a
	// listing that was whole is a Complete. A stream that ends without one is not
	// complete. An error ends the stream.
	//
	// The caller makes no other call on the provider or the session from inside its
	// loop over the stream, and waits there for nothing that needs one: over a wire
	// with one pipe, the answer can wait behind the stream's own next record for ever.
	Collect(ctx context.Context, u Unit) iter.Seq2[Record, error]

	// Close ends the session.
	Close() error
}

// Identity is who a scan runs as. The core stores it with the scan and never stores a
// credential.
type Identity struct {
	// PrincipalId is the lasting principal: for an assumed role, the role and not the
	// session.
	PrincipalId string `json:"PrincipalId,omitempty"`

	// SubAccountId is where the credentials live. It is empty where the provider has no
	// such notion.
	SubAccountId string `json:"SubAccountId,omitempty"`

	// Attributes holds provider detail, such as the tenant.
	Attributes map[string]string `json:"Attributes,omitempty"`
}

// Partition is one separate part of a provider, such as an AWS partition or an Azure
// cloud.
type Partition struct {
	// PartitionId is "aws", "aws-cn" or "aws-us-gov" on AWS, and one fixed value where
	// a provider has no partitions.
	PartitionId string `json:"PartitionId,omitempty"`

	// PartitionName is the partition's name for a reader.
	PartitionName string `json:"PartitionName,omitempty"`
}

// SubAccount is an AWS account, an Azure subscription or a Google Cloud project.
type SubAccount struct {
	// SubAccountId is the provider's ID of the Sub Account.
	SubAccountId string `json:"SubAccountId,omitempty"`

	// SubAccountName is its name for a reader.
	SubAccountName string `json:"SubAccountName,omitempty"`

	// SubAccountType is the provider's kind of Sub Account.
	SubAccountType string `json:"SubAccountType,omitempty"`

	// PartitionId is the partition the Sub Account is in.
	PartitionId string `json:"PartitionId,omitempty"`

	// BillingAccount is the account that pays. It is zero when the identity cannot see
	// it.
	BillingAccount BillingAccount `json:"BillingAccount,omitzero"`
}

// BillingAccount is the account that pays for a Sub Account.
type BillingAccount struct {
	// BillingAccountId is the provider's ID of the billing account.
	BillingAccountId string `json:"BillingAccountId,omitempty"`

	// BillingAccountName is its name for a reader.
	BillingAccountName string `json:"BillingAccountName,omitempty"`

	// BillingAccountType is the provider's kind of billing account.
	BillingAccountType string `json:"BillingAccountType,omitempty"`
}

// Region is one Region of a provider.
type Region struct {
	// RegionId is the provider's ID of the Region, as in "us-east-1".
	RegionId string `json:"RegionId,omitempty"`

	// RegionName is its name for a reader.
	RegionName string `json:"RegionName,omitempty"`

	// AvailabilityZones are the zones of the Region.
	AvailabilityZones []string `json:"AvailabilityZones,omitempty"`
}

// PermissionCheck is what the provider says about the permissions of an identity.
type PermissionCheck struct {
	// Missing are the permissions that the identity does not have.
	Missing []string `json:"Missing,omitempty"`

	// Unknown holds the permissions that the provider gave no clear answer for, with why.
	Unknown map[string]string `json:"Unknown,omitempty"`

	// Limits says, for a reader, what the provider's answer leaves out.
	Limits []string `json:"Limits,omitempty"`
}

// Unit is one scan unit: one collector run in one scope.
type Unit struct {
	// CollectorId names the collector to run.
	CollectorId string `json:"CollectorId,omitempty"`

	// PartitionId is the partition of the scope.
	PartitionId string `json:"PartitionId,omitempty"`

	// SubAccountId is the Sub Account of the scope.
	SubAccountId string `json:"SubAccountId,omitempty"`

	// RegionId is the Region of the scope. It is empty for a collector that is not
	// regional.
	RegionId string `json:"RegionId,omitempty"`
}
