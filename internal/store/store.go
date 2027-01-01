package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/icearp/disco/internal/change"
)

// The errors of a file that a backend will not open.
var (
	// ErrNothingThere is the error of a file that is to be opened as it is, and that is
	// not there or that no store has written its tables to.
	ErrNothingThere = errors.New("there is no database in the file")

	// ErrNotDisco is the error of a file that is not a disco database.
	ErrNotDisco = errors.New("the file is not a disco database")

	// ErrOlderFile is the error of a database with an older schema than this build
	// reads. Only a migration brings it up to date.
	ErrOlderFile = errors.New("the database has an older schema than this build of disco reads")

	// ErrNewerFile is the error of a database with a newer schema than this build
	// reads.
	ErrNewerFile = errors.New("the database has a newer schema than this build of disco reads")
)

// ErrClosed is the error of a call on a store after Close.
var ErrClosed = errors.New("the store is closed")

// ErrBusy is the error of a write that could not begin, and of a database that could
// not be opened, because another process kept the database locked for as long as the
// store waits. Nothing of the write is stored.
var ErrBusy = errors.New("another process kept the database locked")

// The errors of a unit's staging.
var (
	// ErrEnded is the error of a call on a staging after the unit has ended.
	ErrEnded = errors.New("the unit has ended")

	// ErrNoResourceId is the error of a record with an empty ResourceId.
	ErrNoResourceId = errors.New("the record has no ResourceId")

	// ErrOtherSubAccount is the error of a record whose Sub Account is not its unit's.
	// The end of a unit checks the lock of the unit's Sub Account alone, so such a
	// record would be written under a lock that nothing checked.
	ErrOtherSubAccount = errors.New("the record's Sub Account is not its unit's")
)

// StaleAfter is how old the heartbeat of a scan lock may be. A lock with an older
// heartbeat is taken over: the scan that held it is taken for dead. A store may keep
// a heartbeat to the second, and then takes a lock over up to a second later.
const StaleAfter = 5 * time.Minute

// ErrNoLock is the error of a scan that does not hold the scan lock it needs. It took
// none, it gave the lock up, or another scan took the lock over.
var ErrNoLock = errors.New("the scan does not hold the scan lock")

// ErrSuperseded is the error of a scan that asks for the scan lock of a Sub Account
// that a later scan has written a unit of. The scan may not write it any more: what
// it would store is older than what is there.
var ErrSuperseded = errors.New("a later scan has written the Sub Account")

// ErrNoScan is the error of a call that names a scan the store does not hold.
var ErrNoScan = errors.New("the store holds no such scan")

// ErrScanState is the error of ending a scan in a state that is no end: any but
// [ScanEnded] and [ScanInterrupted].
var ErrScanState = errors.New("a scan ends as ended or as interrupted")

// ScanState says whether a scan runs.
type ScanState string

// The states of a scan.
const (
	// ScanRunning is the state of a scan from its beginning to its end.
	ScanRunning ScanState = "Running"

	// ScanEnded is the state of a scan that ran to its end.
	ScanEnded ScanState = "Ended"

	// ScanInterrupted is the state of a scan that was stopped before its end, and of
	// a scan that was marked as dead.
	ScanInterrupted ScanState = "Interrupted"
)

// NewScan is what a scan's row holds from the scan's beginning.
type NewScan struct {
	// ServiceProviderName is the provider that the scan is of.
	ServiceProviderName string

	// PrincipalId is the identity that the scan runs under, as the provider's session
	// names it.
	PrincipalId string

	// PluginVersion is the version of the provider's plugin.
	PluginVersion string

	// PluginSHA256 is the SHA-256 of the plugin's executable, in hexadecimal, as the
	// one who starts the plugin gave it. It tells one build of the plugin from another.
	PluginSHA256 string

	// RulesSHA256 is the SHA-256, in hexadecimal, over the redaction rules of the scan, as
	// its caller gave it. It is empty for a scan that redacted nothing.
	RulesSHA256 string

	// Options is what the caller keeps of the scan's request: what the scan was asked
	// to include, as the caller wrote it. The store keeps the text and does not read
	// it.
	Options string

	// Started is when the scan began.
	Started time.Time
}

// Scan is a scan's row.
type Scan struct {
	NewScan

	// ScanId is the scan's number. A later scan has a higher one.
	ScanId int64

	// State says whether the scan runs.
	State ScanState

	// Heartbeat is when the scan last said that it runs: when it began, at its
	// last call of Lock that gave no error, or at its last heartbeat with a lock held.
	Heartbeat time.Time

	// Ended is when the scan ended, and the zero time for a scan that runs. For a scan
	// that was marked as dead it is the scan's last heartbeat.
	Ended time.Time
}

// AsOf returns the row as a BeginScan at now would leave it: a scan that says it runs and
// whose heartbeat is stale has died, and ended when it was last heard of. It is for one
// who shows a scan and writes nothing.
func (s Scan) AsOf(now time.Time) Scan {
	if s.State == ScanRunning && now.Truncate(time.Second).Sub(s.Heartbeat) > StaleAfter {
		s.State, s.Ended = ScanInterrupted, s.Heartbeat
	}
	return s
}

// SubAccount names a Sub Account of one service provider.
type SubAccount struct {
	ServiceProviderName string
	SubAccountId        string
}

// LockedError is the error of a Sub Account whose scan lock another scan holds.
type LockedError struct {
	SubAccount

	// ScanId is the scan that holds the lock.
	ScanId int64

	// Heartbeat is when that scan last said that it runs.
	Heartbeat time.Time
}

func (e *LockedError) Error() string {
	return fmt.Sprintf("scan %d holds the Sub Account %s of %s, and was last heard of at %s",
		e.ScanId, e.SubAccountId, e.ServiceProviderName, e.Heartbeat.Format(time.RFC3339))
}

// DamagedError is the error of a store whose check found damage in what it holds.
type DamagedError struct {
	// Findings holds what the check found in the backend's own words. They can name
	// tables, indexes and pages, so they are text for a log.
	Findings []string

	// References counts the references that name a row which is not there.
	References []BrokenReferences
}

// BrokenReferences counts the references from the rows of the table From that name a
// row of the table To which is not there. A row can hold more than one, and From and
// To can be one table. The names are the backend's.
type BrokenReferences struct {
	From  string
	To    string
	Count int
}

func (e *DamagedError) Error() string {
	found := slices.Clone(e.Findings)
	for _, broken := range e.References {
		found = append(found, fmt.Sprintf("%d references from %s to %s name no row", broken.Count, broken.From, broken.To))
	}
	return "the database is damaged: " + strings.Join(found, "; ")
}

// Outcome is how a scan unit ended.
type Outcome string

// The outcomes of the design's table of unit outcomes.
const (
	Complete    Outcome = "Complete"
	Partial     Outcome = "Partial"
	Denied      Outcome = "Denied"
	NotEnabled  Outcome = "NotEnabled"
	Unsupported Outcome = "Unsupported"
	Failed      Outcome = "Failed"
	NotRun      Outcome = "NotRun"
)

// QuotaType is the resource type of a quota. A store keeps a quota as it keeps a resource,
// with its versions and its changes, and its views tell the two apart. The only
// change that a store logs of one is Modified. A quota comes or goes when the provider
// changes its list, or when the plugin covers more services. That is no change in the
// account, and it can be thousands of quotas at once.
const QuotaType = "Quota"

// Unit is one scan unit as a store needs to know it: one collector run in one scope,
// in one scan.
type Unit struct {
	ScanId              int64
	ServiceProviderName string
	CollectorId         string

	// ServiceName is the service of the collector's resources.
	ServiceName  string
	SubAccountId string

	// RegionId is empty for a collector that is not regional.
	RegionId string

	// ResourceTypes are the types whose completeness the collector vouches for.
	ResourceTypes []string

	// Schema is the collector's schema in this scan.
	Schema change.Schema

	// Replacement says, for each resource type, what shows that a resource was
	// replaced.
	Replacement map[string]string

	// Started is when the unit's run began.
	Started time.Time
}

// Record is one resource as a unit sent it, ready to store: its properties are in
// canonical form and its content hash is set.
type Record struct {
	change.Version

	ManagedBy        string
	OwnerAccountId   string
	OwnerAccountName string

	// KeepIfReferenced marks a resource that stays only while another one refers to it:
	// see [Store.DropUnreferenced].
	KeepIfReferenced bool
}

// End is how a unit ended.
type End struct {
	Outcome Outcome

	// Ended is when the unit's run ended.
	Ended time.Time

	// Error says what ended a unit that is not Complete.
	Error string
}

// Rules runs the change rules for one finished unit: change.Apply.
type Rules func(ctx context.Context, inventory change.Inventory, unit change.Unit) error

// Staging takes the records of one unit as they arrive, and ends the unit. One
// goroutine uses it.
type Staging interface {
	// Stage keeps one record until the unit ends. A record with a ResourceId that the
	// unit has staged before takes the place of that record. Stage fails with
	// [ErrNoResourceId] for a record with no ResourceId, with [ErrOtherSubAccount] for
	// one whose Sub Account is not the unit's, with [ErrEnded] after the unit's end, and
	// with [ErrClosed] after the store's Close.
	Stage(ctx context.Context, record Record) error

	// Complete ends the unit in one transaction: it runs the rules over the staged
	// records and the inventory, carries out their steps and writes the unit's
	// outcome. Only a unit that ends Complete has its missing resources read as gone.
	// When Complete returns an error, nothing of the unit is stored. That error is
	// ErrBusy when another process kept the database locked, and ErrNoLock when the
	// unit's scan does not hold the scan lock of the unit's Sub Account. Either way
	// the staging has ended.
	Complete(ctx context.Context, end End, rules Rules) error

	// Discard ends the staging and stores nothing of the unit.
	Discard(ctx context.Context) error
}

// Change is one entry of the change log.
type Change struct {
	change.Change

	// ChangePeriodStart is when the earlier state was last seen: the start of the
	// earlier unit run. It is the zero time where there is none.
	ChangePeriodStart time.Time

	// ChangePeriodEnd is when the new state was found: the end of the unit's run.
	ChangePeriodEnd time.Time
}

// UnitRun is the outcome row of one unit in one scan.
type UnitRun struct {
	ServiceProviderName string
	CollectorId         string
	SubAccountId        string
	RegionId            string

	// Outcome is that of the unit's last attempt in the scan.
	Outcome Outcome

	// Attempts counts the times the unit ended in the scan.
	Attempts int

	// RecordCount counts the records staged in the attempt that gave the outcome.
	RecordCount int

	// UnreadCount adds up the unread calls of that attempt's records.
	UnreadCount int
	Error       string

	// Started is when the unit's first try in the scan began, and Ended is when the
	// attempt that gave the outcome ended.
	Started time.Time
	Ended   time.Time
}

// Store is the inventory.
type Store interface {
	// BeginScan records a new scan, which runs, and returns its ScanId. The scan's
	// first heartbeat is its start. BeginScan first marks each scan that died as
	// ScanInterrupted: a scan that says it runs and whose heartbeat is older than
	// StaleAfter at the new scan's start. It gives ErrBusy when another process kept
	// the database locked.
	BeginScan(ctx context.Context, scan NewScan) (scanId int64, err error)

	// Scans returns the row of every scan, the latest scan first.
	Scans(ctx context.Context) ([]Scan, error)

	// ReadScan returns a scan's row.
	ReadScan(ctx context.Context, scanId int64) (scan Scan, found bool, err error)

	// EndScan records that a scan ended at now, as ScanEnded or as ScanInterrupted,
	// whatever its row said before. It gives ErrScanState for any other state, and
	// changes nothing then. It gives ErrNoScan for a scan the store does not hold, and ErrBusy when another
	// process kept the database locked.
	EndScan(ctx context.Context, scanId int64, state ScanState, now time.Time) error

	// Lock takes the scan locks of a scan: one for each Sub Account that the scan will
	// write. It takes all of them or none. Where another scan holds one of them, Lock
	// gives a *LockedError, unless that scan's heartbeat is older than StaleAfter at
	// now: such a scan loses every lock it holds. Where a later scan has written a
	// unit of one of them, Lock gives ErrSuperseded. Every lock that the scan holds
	// already gets now as its heartbeat, also when the call names no Sub Account. So
	// does the scan's row, which then says that the scan runs and has no end,
	// whatever it said before.
	// Lock gives ErrBusy when another process kept the database locked.
	Lock(ctx context.Context, scanId int64, subAccounts []SubAccount, now time.Time) error

	// Locked gives a *LockedError where a scan holds the scan lock of one of the Sub
	// Accounts, with a heartbeat that is not older than StaleAfter at now, and nil where
	// none does. It takes no lock and changes nothing, so another scan can take one
	// right after.
	Locked(ctx context.Context, subAccounts []SubAccount, now time.Time) error

	// Heartbeat says that a scan runs at now, for every lock it holds and in the
	// scan's row, as Lock does. It gives ErrNoLock when the scan holds none, and ErrBusy when another process kept the
	// database locked.
	Heartbeat(ctx context.Context, scanId int64, now time.Time) error

	// Unlock gives up the locks that a scan holds. A scan that holds none gets no
	// error. It gives ErrBusy when another process kept the database locked.
	Unlock(ctx context.Context, scanId int64) error

	// BeginUnit opens the staging of one unit of a scan.
	BeginUnit(ctx context.Context, unit Unit) (Staging, error)

	// DropUnreferenced takes out each resource marked KeepIfReferenced that is not in use.
	// One is in use when a resource of another type, which has no mark or is in use itself,
	// refers to it with its current version: by an edge to its ResourceId, by having it as
	// its parent, or by its unique ID as a whole text in the properties, where the two are
	// in the same Region. It takes them out of the Sub Accounts whose scan locks the scan
	// holds, and a scan calls it when its units have ended. A resource
	// that the scan itself logged as new goes with that change, as if it had never
	// arrived. Any other is logged as deleted, at now. DropUnreferenced gives ErrNoLock
	// for a scan that holds no lock, and ErrBusy when another process kept the database
	// locked.
	DropUnreferenced(ctx context.Context, scanId int64, now time.Time) error

	// Changes returns the changes a scan has logged, in the order it logged them.
	Changes(ctx context.Context, scanId int64) ([]Change, error)

	// CountChanges returns how many changes of each type a scan has logged. A type with
	// none is left out.
	CountChanges(ctx context.Context, scanId int64) (map[change.Type]int, error)

	// Resources returns the resources that exist and that the filter lets through, with
	// the named columns of CurrentResource, or with all of them where none is named. They
	// are in the order of provider, Sub Account, Region, type and ResourceId.
	Resources(ctx context.Context, filter ResourceFilter, columns ...string) (List, error)

	// Known returns the resources that have a text as their ResourceId or as their unique
	// ID, and those that had it and are gone, in the order in which the store got them. A
	// quota is not among them.
	Known(ctx context.Context, id string) ([]Known, error)

	// Renames returns for each of the resources the rows that a rename or a move joins with
	// it, before it and after it, and itself. The first is the one that was renamed first.
	Renames(ctx context.Context, resourceKeys []int64) (map[int64][]Known, error)

	// ResourceAsOf returns a resource as the inventory had it once a scan had ended, or as
	// it is now for Latest: one row with the columns of CurrentResource and the column
	// Relationships, which holds the edges of that version, each with its target at that
	// time. An edge that names its target by the unique ID has the ResourceId of the one
	// resource with that ID in the source's provider and Region. Where there is none, or
	// there are several, it has the unique ID. There is no row where the resource did not exist then. The columns that
	// are not of a version are as they are now. LastSeenScanId and LastSeenTime are null
	// where they are of a later scan.
	ResourceAsOf(ctx context.Context, resourceKey, scanId int64) (List, error)

	// Related returns the relationships that the filter lets through of a resource that
	// exists, with the column Direction and those of CurrentRelationship. Direction is out
	// for an edge of the resource, in for an edge to it, parent for its parent and child for
	// a resource that has it as its parent. Of parent and child, the ResourceId is the
	// child's and the TargetResourceId the parent's, and the RelationshipType and the
	// PropertyPath are null. The target of an edge is as in ResourceAsOf. The order is parent, out, in, child, and then that of the type
	// and the ResourceId at the other end, and of the PropertyPath.
	Related(ctx context.Context, resourceKey int64, filter RelatedFilter) (List, error)

	// History returns the changes of the resources, and those of each resource that became
	// one of them by a rename or a move, the latest first, with the columns of ChangeLog. The
	// change by which one of them became another resource is among them.
	History(ctx context.Context, resourceKeys []int64) (List, error)

	// Quotas returns the quotas that exist and that the filter lets through, with the named
	// columns of CurrentQuota, or with all of them where none is named. The one of whose
	// limit most is used comes first, and those with no usage come last.
	Quotas(ctx context.Context, filter QuotaFilter, columns ...string) (List, error)

	// ChangeLog returns the changes that the filter lets through, the latest first, with
	// the named columns of the view of that name, or with all of them where none is named.
	ChangeLog(ctx context.Context, filter ChangeFilter, columns ...string) (List, error)

	// ScansWithGaps returns the ScanIds of the scans that have a unit which did not read
	// all that it was to read, the latest first: one that ended as Partial, Denied, Failed
	// or NotRun, or that has unread calls.
	ScansWithGaps(ctx context.Context) ([]int64, error)

	// UnitRuns returns the outcome rows of a scan, in the order the units first ended.
	UnitRuns(ctx context.Context, scanId int64) ([]UnitRun, error)

	// Current returns the resource that exists under a ResourceId, with its current
	// version.
	Current(ctx context.Context, serviceProviderName, resourceId string) (record Record, found bool, err error)

	// Check looks for damage in what the store holds. It gives a *DamagedError that
	// holds what it found. A check that could not run gives the error of that, which
	// is no *DamagedError.
	Check(ctx context.Context) error

	// Close releases the store. A call on the store after it gives ErrClosed.
	Close() error
}
