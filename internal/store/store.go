package store

import (
	"context"
	"errors"
	"time"

	"github.com/icearp/disco/internal/change"
)

// The errors of a file that a backend will not open.
var (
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
)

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
	// unit has staged before takes the place of that record.
	Stage(ctx context.Context, record Record) error

	// Complete ends the unit in one transaction: it runs the rules over the staged
	// records and the inventory, carries out their steps and writes the unit's
	// outcome. Only a unit that ends Complete has its missing resources read as gone.
	// When Complete returns an error, nothing of the unit is stored. That error is
	// ErrBusy when another process kept the database locked. Either way the
	// staging has ended.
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
	Outcome             Outcome

	// Attempts counts the times the unit ended in the scan.
	Attempts int

	// RecordCount counts the records staged in the unit's last attempt.
	RecordCount int

	// UnreadCount adds up the unread calls of that attempt's records.
	UnreadCount int
	Error       string

	// Started is when the unit's first try in the scan began, and Ended is when its
	// last try ended.
	Started time.Time
	Ended   time.Time
}

// Store is the inventory.
type Store interface {
	// BeginScan records a new scan and returns its ScanId. It gives ErrBusy when
	// another process kept the database locked.
	BeginScan(ctx context.Context, started time.Time) (scanId int64, err error)

	// BeginUnit opens the staging of one unit of a scan.
	BeginUnit(ctx context.Context, unit Unit) (Staging, error)

	// Changes returns the changes a scan has logged, in the order it logged them.
	Changes(ctx context.Context, scanId int64) ([]Change, error)

	// UnitRuns returns the outcome rows of a scan, in the order the units first ended.
	UnitRuns(ctx context.Context, scanId int64) ([]UnitRun, error)

	// Current returns the resource that exists under a ResourceId, with its current
	// version.
	Current(ctx context.Context, serviceProviderName, resourceId string) (record Record, found bool, err error)

	// Close releases the store. A call on the store after it gives ErrClosed.
	Close() error
}
