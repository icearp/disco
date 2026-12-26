package engine

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// ErrNoClaim is what ended a unit whose stream ended with no complete claim and no
// error.
var ErrNoClaim = errors.New("the stream ended without the complete claim")

// ErrBrokenStream is the error of a stream that the engine cannot read: one with a
// record that is not a [plugin.Resource], a [plugin.Quota] or a [plugin.Complete]
// value, as a nil record and a pointer to a record are, or with a record after the
// complete claim. A transport gives the engine values only and ends a stream at its
// claim, the one of [plugin.InProcess] included, so the error shows a session that is
// used with no transport.
var ErrBrokenStream = errors.New("the provider's stream broke the contract")

// ErrNoRedactor is the error of a Runner with no Redactor. A caller that wants nothing
// replaced says so with [redact.None].
var ErrNoRedactor = errors.New("the runner has no redactor")

// Redactor replaces the secrets in a record, or none of them, as [redact.None] does. The
// units of a scan use it from several goroutines at once.
type Redactor interface {
	// Properties takes a record's properties in stored form, and returns them so.
	Properties(stored jsontext.Value, paths redact.Paths) (jsontext.Value, error)

	// Tags leaves the map it is given as it is.
	Tags(tags map[string]string) map[string]string
}

// Runner runs the scan units of one provider's session into one store.
type Runner struct {
	// From is the session of the scan's provider.
	From plugin.Session

	// Redactor redacts each record before it is hashed and stored. A Runner without one
	// runs no unit.
	Redactor Redactor

	// Into is the inventory.
	Into store.Store

	// Now gives the time at which a unit's run starts and ends, and the time of a
	// scan's locks and of each heartbeat. A scan calls it from several goroutines at
	// once.
	Now func() time.Time

	// Concurrency is how many units of a scan run at once. Less than one is one.
	Concurrency int

	// UnitTimeout is how long a unit may keep its read loop waiting for records,
	// counted over the whole unit. The time that the loop takes to stage a record of
	// its own unit does not count. Zero, or less, is no time-out.
	//
	// In a scan, the time that the engine takes to stage a record of any unit does not
	// count for any unit: the units may share one pipe, on which the records of one
	// wait while another is staged.
	UnitTimeout time.Duration

	// Settled, where it is not nil, is given each unit of a scan that has ended and
	// that the scan will not run again, once and with its last end. A scan calls it from
	// one goroutine at a time, and waits for it. A unit that the scan did not come to is
	// not given.
	Settled func(Result)

	// clocks is the set of the clocks of a scan's units. It is nil for a unit that
	// runs alone.
	clocks *clocks
}

// Unit is one scan unit to run: one collector in one scope, in one scan.
type Unit struct {
	// ScanId is the scan that the unit belongs to, as [store.Store.BeginScan] gave it.
	ScanId int64

	// ServiceProviderName is the provider's name, from its descriptor.
	ServiceProviderName string

	// Collector is the unit's entry in the provider's catalog.
	Collector plugin.Collector

	// PartitionId is the partition of the unit's Sub Account.
	PartitionId string

	// SubAccountId is the Sub Account that the unit lists. The scan holds its lock.
	SubAccountId string

	// RegionId is the Region that the unit lists. It is empty for a collector that is
	// not regional.
	RegionId string
}

// Ended is how a unit's run ended.
type Ended struct {
	// Outcome is the unit's outcome, as the design's table of unit outcomes gives it.
	Outcome store.Outcome

	// Cause is what ended a unit that is not [store.Complete]. Where the provider's
	// stream ended with an error, Cause is that error or wraps it, but for a unit that
	// timed out: its Cause is [ErrUnitTimedOut], and not the cancellation that the
	// time-out caused.
	Cause error

	// Again says that the table has the unit tried once more at the end of the scan.
	Again bool

	// Records counts the records of the unit that the engine staged, whether or not
	// they are stored.
	Records int

	// Stored says that the unit's records and its outcome row are in the store. It is
	// false for a unit whose write could not start because another process kept the
	// database locked, which is [store.ErrBusy]: nothing of that unit is stored, its
	// outcome row included.
	Stored bool
}

// stream is what a unit's stream gave.
type stream struct {
	// arrived counts the records that were staged.
	arrived int

	// claim says that the complete claim arrived.
	claim bool

	// err is the error that ended the stream: the provider's, or the core's own for a
	// record it refused.
	err error
}

// RunUnit runs one unit to its end and ends it in the store. The outcome of a unit is
// not an error: RunUnit gives an error only where the scan cannot go on, as for a
// fault of the store, a scan that has lost its scan lock, which is [store.ErrNoLock],
// a runner with no redactor, which is [ErrNoRedactor], a catalog entry with a path that
// is no path, which is [canon.ErrBadPath], or with an unknown sign of a replacement,
// which is [change.ErrUnknownReplacement], and [ErrBrokenStream].
//
// The unit is ended in the store also when ctx has ended, so that a unit that was
// cancelled has its outcome row. A unit whose waits for records add up to the runner's
// UnitTimeout is cancelled, and its cause is [ErrUnitTimedOut] or wraps it.
func (r Runner) RunUnit(ctx context.Context, unit Unit) (Ended, error) {
	return r.runUnit(ctx, unit, nil)
}

// runUnit runs one unit as RunUnit does. Where incomplete is a unit, it is one that the
// unit ran after and that was not complete, so the unit cannot be complete either: a
// complete claim of its own is not taken, and nothing of it is read as deleted. It ends
// as a unit with no claim does, with the cause ErrEarlierNotComplete. Its outcome row
// names incomplete, and so does that of a unit that made no claim.
func (r Runner) runUnit(ctx context.Context, unit Unit, incomplete *Unit) (Ended, error) {
	staging, stored, err := r.begin(ctx, unit)
	if err != nil {
		return Ended{}, err
	}
	got, err := r.read(ctx, staging, unit, stored)
	if err != nil {
		return Ended{}, errors.Join(err, staging.Discard(context.WithoutCancel(ctx)))
	}
	ended := classify(got)
	text := reason(ended.Cause)
	if incomplete != nil && (ended.Outcome == store.Complete || errors.Is(ended.Cause, ErrNoClaim)) {
		cause := fmt.Errorf("%w: the unit of %s", ErrEarlierNotComplete, incomplete.Collector.CollectorId)
		if ended.Outcome != store.Complete {
			cause = fmt.Errorf("%w, and %w", ErrNoClaim, cause)
		}
		ended, text = Ended{Outcome: store.Failed, Cause: cause, Again: true}, cause.Error()
	}
	ended.Records = got.arrived
	return r.end(ctx, staging, unit, ended, text)
}

// begin begins a unit in the store.
func (r Runner) begin(ctx context.Context, unit Unit) (store.Staging, store.Unit, error) {
	if r.Redactor == nil {
		return nil, store.Unit{}, ErrNoRedactor
	}
	types := unit.Collector.ResourceTypes
	schemaFor := schemaOf
	if len(types) == 0 {
		// A collector that vouches for no resource type is one of quotas.
		types, schemaFor = []string{store.QuotaType}, quotaSchema
	}
	schema, err := schemaFor(unit.Collector)
	if err != nil {
		return nil, store.Unit{}, err
	}
	stored := store.Unit{
		ScanId: unit.ScanId, ServiceProviderName: unit.ServiceProviderName,
		CollectorId: unit.Collector.CollectorId, ServiceName: unit.Collector.ServiceName,
		SubAccountId: unit.SubAccountId, RegionId: unit.RegionId,
		ResourceTypes: types, Schema: schema, Replacement: unit.Collector.Replacement,
		Started: r.Now(),
	}
	staging, err := r.Into.BeginUnit(ctx, stored)
	if err != nil {
		return nil, store.Unit{}, fmt.Errorf("begin the unit of %s: %w", stored.CollectorId, err)
	}
	return staging, stored, nil
}

// end ends a unit in the store with its outcome and the error text of its outcome
// row. It ends the unit also when ctx has ended. A unit whose write could not start
// is reported as whenBusy has it.
func (r Runner) end(ctx context.Context, staging store.Staging, unit Unit, ended Ended, text string) (Ended, error) {
	end := store.End{Outcome: ended.Outcome, Ended: r.Now(), Error: text}
	err := staging.Complete(context.WithoutCancel(ctx), end, change.Apply)
	switch {
	case err == nil:
		ended.Stored = true
		return ended, nil
	case errors.Is(err, store.ErrBusy):
		return whenBusy(ended, err), nil
	}
	return Ended{}, fmt.Errorf("end the unit of %s: %w", unit.Collector.CollectorId, err)
}

// read reads the unit's stream to its end and stages its records. The error it returns
// is a fault of the store, or ErrBrokenStream. What ended the stream is in the stream it
// returns.
//
// Inside the loop it makes no call on the provider or the session, as the contract of
// Collect asks.
func (r Runner) read(ctx context.Context, staging store.Staging, unit Unit, stored store.Unit) (stream, error) {
	var got stream
	wire := plugin.Unit{
		CollectorId: unit.Collector.CollectorId, PartitionId: unit.PartitionId,
		SubAccountId: unit.SubAccountId, RegionId: unit.RegionId,
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	set := r.clocks
	if set == nil {
		set = newClocks()
	}
	clock := set.start(r.UnitTimeout, func() { cancel(ErrUnitTimedOut) })
	defer clock.stop()

	for record, err := range r.From.Collect(ctx, wire) {
		clock.stand()
		if err != nil {
			got.err = err
			break
		}
		refused, err := stage(ctx, staging, record, stored, r.Redactor, &got)
		if ended := givenUp(ctx, err); ended != nil {
			// The store gave the staging up because the unit's context ended. That is
			// how the stream ended, and the unit still gets its outcome row.
			got.err = ended
			break
		}
		if err != nil {
			return stream{}, err
		}
		if refused != nil {
			// Leaving the loop cancels the request. The core's own error decides the
			// outcome, and not the Canceled that the plugin then answers with.
			got.err = refused
			break
		}
		clock.run()
	}
	if errors.Is(context.Cause(ctx), ErrUnitTimedOut) && errors.Is(got.err, context.Canceled) {
		// A transport ends a cancelled stream with Canceled, whoever cancelled it. The
		// cause tells the engine's own time-out from the caller's cancellation. The
		// time-out takes the place of the Canceled that it caused, so that no caller
		// reads a time-out as a cancellation.
		got.err = ErrUnitTimedOut
	}
	return got, nil
}

// givenUp returns how the stream ended when an error of the store is the end of the
// unit's context, and nil for any other error. The store gives up with the context's
// error or, where it waited for its writer, with the context's cause: the engine's
// time-out, or a cause of the caller's own, as [os/signal.NotifyContext] sets one. The
// result is the context's error in each case, so that the unit ends by the row of a
// cancellation or of a time-out.
func givenUp(ctx context.Context, err error) error {
	ended := ctx.Err()
	switch {
	case ended == nil:
		return nil
	case errors.Is(err, ended):
		return err
	case errors.Is(err, context.Cause(ctx)):
		return fmt.Errorf("%w: %w", ended, err)
	}
	return nil
}

// stage stages one record of a stream. It returns the core's own error for a record
// that the core refuses, and as its second result a fault that stops the scan.
func stage(ctx context.Context, staging store.Staging, record plugin.Record, unit store.Unit, redactor Redactor, got *stream) (refused, fault error) {
	if got.claim {
		return nil, fmt.Errorf("the unit of %s: %w: a record came after the complete claim", unit.CollectorId, ErrBrokenStream)
	}
	switch record := record.(type) {
	case plugin.Complete:
		got.claim = true
		return nil, nil
	case plugin.Quota:
		if !slices.Contains(unit.ResourceTypes, store.QuotaType) {
			return fmt.Errorf("the quota %q: %w", record.QuotaId, ErrMisplacedQuota), nil
		}
		resource, err := quotaAsResource(record)
		if err != nil {
			return fmt.Errorf("the quota %q: %w", record.QuotaId, err), nil
		}
		return stage(ctx, staging, resource, unit, redactor, got)
	case plugin.Resource:
		ready, err := storedRecord(record, unit, redactor)
		if err != nil {
			return fmt.Errorf("the record %q: %w", record.ResourceId, err), nil
		}
		err = staging.Stage(ctx, ready)
		if errors.Is(err, store.ErrNoResourceId) {
			return store.ErrNoResourceId, nil
		}
		if err != nil {
			return nil, fmt.Errorf("stage a record of %s: %w", unit.CollectorId, err)
		}
		got.arrived++
		return nil, nil
	}
	return nil, fmt.Errorf("the unit of %s: %w: a record of the type %T", unit.CollectorId, ErrBrokenStream, record)
}

// classify gives a stream its row in the design's table of unit outcomes.
func classify(got stream) Ended {
	switch {
	case got.err == nil && got.claim:
		return Ended{Outcome: store.Complete}
	case got.err == nil:
		return Ended{Outcome: store.Failed, Cause: ErrNoClaim, Again: true}
	case errors.Is(got.err, plugin.ErrRecordCount):
		// The table gives a wrong record count Failed, also after records.
		return Ended{Outcome: store.Failed, Cause: got.err, Again: true}
	}
	ended := byError(got.err)
	if got.arrived > 0 {
		ended.Outcome = store.Partial
	}
	return ended
}

// byError gives the row of an error that ended a stream before a record arrived.
func byError(err error) Ended {
	ended := Ended{Outcome: store.Failed, Cause: err}
	switch {
	case errors.Is(err, plugin.ErrAccessDenied):
		ended.Outcome = store.Denied
	case errors.Is(err, plugin.ErrNotEnabled):
		ended.Outcome = store.NotEnabled
	case errors.Is(err, plugin.ErrUnsupported):
		ended.Outcome = store.Unsupported
	case errors.Is(err, plugin.ErrRecordTooLarge), refusedByTheCore(err):
		// It would fail the same way.
	case errors.Is(err, plugin.ErrCredentialsExpired), errors.Is(err, context.Canceled):
		// The scan stops, or was stopped.
	default:
		// Throttled, Unavailable, Internal and a time-out: a reason that may pass.
		ended.Again = true
	}
	return ended
}

// refusedByTheCore reports whether an error is the core's own, for a record that it
// refused.
func refusedByTheCore(err error) bool {
	return errors.Is(err, canon.ErrNotStorable) || errors.Is(err, store.ErrNoResourceId) ||
		errors.Is(err, ErrOtherSubAccount) || errors.Is(err, ErrMisplacedQuota)
}

// whenBusy gives the row of a unit whose write could not start: Failed, with nothing
// stored, and tried again unless the stream ended with expired credentials or a
// cancellation by the caller.
func whenBusy(read Ended, busy error) Ended {
	stops := errors.Is(read.Cause, plugin.ErrCredentialsExpired) || errors.Is(read.Cause, context.Canceled)
	return Ended{Outcome: store.Failed, Cause: errors.Join(read.Cause, busy), Again: !stops, Records: read.Records}
}

// reason is the text of what ended a unit, for its outcome row: the contract's code of
// a provider's error, and one fixed sentence for anything else. The text of a record
// that could not be stored quotes parts of the record, so it is left out.
func reason(cause error) string {
	own := []error{
		ErrUnitTimedOut, ErrNoClaim, plugin.ErrRecordCount, canon.ErrNotStorable, store.ErrNoResourceId, ErrOtherSubAccount, ErrMisplacedQuota,
	}
	for _, sentinel := range own {
		if errors.Is(cause, sentinel) {
			return sentinel.Error()
		}
	}
	return plugin.ErrorCode(cause)
}
