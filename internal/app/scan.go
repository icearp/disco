package app

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// ErrNoPluginSHA256 is the error of a Scanner that was given no SHA-256 of the plugin's
// executable: a scan's row records which build of the plugin ran the scan.
var ErrNoPluginSHA256 = errors.New("the scanner has no SHA-256 of the plugin's executable")

// Redactor is the engine's redactor, which also redacts a text of a plugin and tells its
// rules from any other for the scan row.
type Redactor interface {
	engine.Redactor

	// Text redacts a text, which stands under the name where that is not empty.
	Text(name, text string) string

	// RulesSHA256 is a SHA-256 in hexadecimal, or empty for a redactor that has no
	// rules and replaces nothing.
	RulesSHA256() string
}

// Scanner runs the scans of one provider's plugin into one store.
type Scanner struct {
	// Provider is the plugin, through its transport.
	Provider plugin.Provider

	// PluginVersion is the version of the plugin's build, for the scan row and for
	// messages. The contract's descriptor does not hold it, so the one who starts the
	// plugin gives it.
	PluginVersion string

	// PluginSHA256 is the SHA-256 of the plugin's executable, in hexadecimal, as the one
	// who starts the plugin read it, for the scan row. A plugin that runs in-process
	// has no executable: its caller gives a value of its own.
	PluginSHA256 string

	// Redactor replaces the secrets of each record before it is hashed and stored.
	Redactor Redactor

	// Store is the inventory.
	Store store.Store

	// Now gives the time of the scan row and of the units' runs. It must not be nil.
	Now func() time.Time

	// Wait, where it is not nil, has a scan wait for the scan locks that other scans
	// hold. Without it such a scan ends with a *LockedError.
	Wait *Wait

	// Planned, where it is not nil, is given how many units the scan has, once the scan
	// is recorded and before its first unit runs. A scan that waits and still loses a
	// lock to another is recorded again, and Planned is called again.
	Planned func(scanId int64, units int)

	// Settled, where it is not nil, is given each unit that has ended and will not run
	// again in the scan, as [engine.Runner] gives them.
	Settled func(Result)
}

// The front ends call no other layer of the core, so these two have a name here too.
type (
	// Result is what became of a unit of a scan.
	Result = engine.Result

	// LockedError is the error of a scan whose Sub Account another scan has locked.
	LockedError = store.LockedError
)

// ScanEnded is the state of a scan that ran to its end.
const ScanEnded = store.ScanEnded

// Wait is how a scan waits for the scan locks of other scans. It waits before it is
// recorded, and without a limit: a scan that dies loses its locks after
// store.StaleAfter.
type Wait struct {
	// Every is the time from one look at the locks to the next.
	Every time.Duration

	// Tell is given the lock that the scan waits for, once for each scan that holds one.
	Tell func(LockedError)
}

// Request is what a scan is asked to cover.
type Request struct {
	// Options are the values of the provider's own flags, by the names of the
	// descriptor's Options.
	Options map[string]string `json:"Options,omitempty"`

	// Only narrows the scan.
	Only engine.Only `json:"Only"`

	// Concurrency is how many units of the scan run at once. Less than one is one.
	Concurrency int `json:"Concurrency,omitzero"`

	// UnitTimeout is how long a unit may keep the core waiting for its records. Zero,
	// or less, is no time-out.
	UnitTimeout time.Duration `json:"UnitTimeout,omitzero"`
}

// Report is what a scan did.
type Report struct {
	// PrincipalId is the identity that the scan ran under. It is empty where no session
	// was opened.
	PrincipalId string

	// ScanId is the scan. It is zero for a scan that ended before it was recorded.
	ScanId int64

	// State is how the scan ended.
	State store.ScanState

	// Stopped is what stopped the scan first, and nil for a scan that ran to its end.
	Stopped error

	// Also is what failed after the scan's run, whether or not that was stopped: the
	// record of its end, the count of its changes or the end of its session. The error of
	// Start holds it too.
	Also error

	// Results holds what became of each unit that the run had, as [engine.Runner.Run]
	// gives them.
	Results []engine.Result

	// Changes counts the changes that the scan has logged, by type. A type with none is
	// left out. It is nil where they could not be counted, which Also then says.
	Changes map[change.Type]int

	// Began and Ended are when the scan began and ended. Its row has them to the second,
	// and has no end where that could not be recorded, which is in the error of Start.
	Began, Ended time.Time
}

// Start runs a new scan. It gives ErrNoPluginSHA256, and does nothing, for a Scanner
// with no PluginSHA256, and engine.ErrNoRedactor for one with no Redactor. It discovers
// and plans the scan before it records the scan, so that a request that cannot be
// scanned leaves no scan row. The row holds the request. Once the scan is recorded, its
// row ends Ended when the engine's run gives no error and Interrupted when it gives
// one, and the Report holds what the scan did also where Start gives an error.
func (s Scanner) Start(ctx context.Context, request Request) (report Report, err error) {
	if s.PluginSHA256 == "" {
		return report, ErrNoPluginSHA256
	}
	if s.Redactor == nil {
		return report, engine.ErrNoRedactor
	}
	descriptor := s.Provider.Descriptor()
	session, err := s.Provider.Open(ctx, request.Options)
	if err != nil {
		report.Stopped = fmt.Errorf("open a session of %s: %w", descriptor.ServiceProviderName, err)
		return report, report.Stopped
	}
	report, err = s.run(ctx, session, descriptor, request)
	if report.Stopped == nil && report.State != store.ScanEnded {
		report.Stopped = err
	}
	unclosed := closeSession(session, descriptor)
	report.Also = errors.Join(report.Also, unclosed)
	return report, errors.Join(err, unclosed)
}

// run runs a scan in a session.
func (s Scanner) run(ctx context.Context, session plugin.Session, descriptor plugin.Descriptor, request Request) (report Report, err error) {
	report.PrincipalId = session.Identity().PrincipalId
	places, err := engine.Discover(ctx, session, request.Only)
	if err != nil {
		return report, fmt.Errorf("find what to scan: %w", err)
	}
	// Plan has the ScanId put in each unit, and the scan is recorded only once the plan
	// holds: the units get the ScanId after.
	units, err := engine.Plan(0, descriptor, places, request.Only)
	if err != nil {
		return report, fmt.Errorf("plan the scan: %w", err)
	}
	options, err := json.Marshal(request, durationsAsText())
	if err != nil {
		return report, fmt.Errorf("record the scan's options: %w", err)
	}
	row := store.NewScan{
		ServiceProviderName: descriptor.ServiceProviderName, PrincipalId: report.PrincipalId,
		PluginVersion: s.PluginVersion, PluginSHA256: s.PluginSHA256, RulesSHA256: s.Redactor.RulesSHA256(), Options: string(options),
	}
	told := map[int64]bool{}
	for {
		if err = s.wait(ctx, units, told); err != nil {
			report.Stopped = err
			return report, err
		}
		tried, lost, err := s.record(ctx, session, request, row, units)
		stopped := tried.Stopped
		if tried.ScanId != 0 {
			report = tried
		}
		report.Stopped = stopped
		// Another scan can take a lock between the wait and the scan's own try.
		if s.Wait == nil || !lost {
			return report, err
		}
	}
}

// wait returns once no scan holds the scan lock of a Sub Account of the units. It waits
// before the scan is recorded, for two reasons: a scan row whose heartbeat stands still
// is marked as dead, and a scan may not write a Sub Account after a scan that was
// recorded later has. told holds the scans that the caller was told of.
func (s Scanner) wait(ctx context.Context, units []engine.Unit, told map[int64]bool) error {
	if s.Wait == nil {
		return nil
	}
	subAccounts := engine.SubAccounts(units)
	for {
		err := s.Store.Locked(ctx, subAccounts, s.Now())
		var locked *LockedError
		if !errors.As(err, &locked) {
			return err //nolint:wrapcheck // the store's error says what it did, and nil is the end of the wait
		}
		if !told[locked.ScanId] {
			told[locked.ScanId] = true
			s.Wait.Tell(*locked)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for scan %d: %w", locked.ScanId, ctx.Err())
		case <-time.After(s.Wait.Every):
		}
	}
}

// record records the scan, runs its units and ends its row: Ended when the engine's run
// gives no error, and Interrupted when it gives one. lost says that the scan got no lock,
// because another scan came first, and that nothing else went wrong. That other scan can
// still hold the lock, or have ended.
func (s Scanner) record(
	ctx context.Context, session plugin.Session, request Request, row store.NewScan, units []engine.Unit,
) (report Report, lost bool, err error) {
	row.Started = s.Now()
	report.PrincipalId, report.Began = row.PrincipalId, row.Started
	report.ScanId, err = s.Store.BeginScan(ctx, row)
	if err != nil {
		report.Stopped = fmt.Errorf("record the scan: %w", err)
		return report, false, report.Stopped
	}
	for index := range units {
		units[index].ScanId = report.ScanId
	}
	if s.Planned != nil {
		s.Planned(report.ScanId, len(units))
	}
	runner := engine.Runner{
		From: session, Redactor: s.Redactor, Into: s.Store, Now: s.Now, Concurrency: request.Concurrency, UnitTimeout: request.UnitTimeout,
		Settled: s.Settled,
	}
	report.Results, err = runner.Run(ctx, units)
	report.State = store.ScanEnded
	if err != nil {
		err = fmt.Errorf("scan %d: %w", report.ScanId, err)
		report.State, report.Stopped = store.ScanInterrupted, err
	}
	report.Ended = s.Now()
	unended := s.end(ctx, report.ScanId, report.State, report.Ended)
	// The count is of a scan that was cut short too, whose context has ended.
	changes, uncounted := s.Store.CountChanges(context.WithoutCancel(ctx), report.ScanId)
	report.Changes, report.Also = changes, errors.Join(unended, uncounted)
	var locked *LockedError
	first := errors.As(err, &locked) || errors.Is(err, store.ErrSuperseded)
	lost = first && report.Also == nil
	return report, lost, errors.Join(err, report.Also)
}

// end records how a scan ended. It does so also when ctx has ended: a scan that was cut
// short ends too.
func (s Scanner) end(ctx context.Context, scanId int64, state store.ScanState, ended time.Time) error {
	if err := s.Store.EndScan(context.WithoutCancel(ctx), scanId, state, ended); err != nil {
		return fmt.Errorf("record that scan %d ended %s: %w", scanId, state, err)
	}
	return nil
}

// durationsAsText has a duration stored as Go writes it, such as "1m30s". JSON v2 has
// no default form for a duration, and its format tag is not on by default.
func durationsAsText() json.Options {
	return json.WithMarshalers(json.MarshalFunc(func(duration time.Duration) ([]byte, error) {
		return json.Marshal(duration.String())
	}))
}

// closeSession ends a session, and says whose it was when that fails.
func closeSession(session plugin.Session, descriptor plugin.Descriptor) error {
	if err := session.Close(); err != nil {
		return fmt.Errorf("close the session of %s: %w", descriptor.ServiceProviderName, err)
	}
	return nil
}
