package app

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// ErrNoPluginSHA256 is the error of a Scanner that was given no SHA-256 of the plugin's
// executable, with which a resume could not tell one build of the plugin from another.
var ErrNoPluginSHA256 = errors.New("the scanner has no SHA-256 of the plugin's executable")

// ErrChanged is the error of a resume that is refused because the scan cannot be
// continued as it began: its provider, the plugin's build or the principal is not
// what the scan began with.
var ErrChanged = errors.New("the scan cannot be resumed as it began")

// OptionsError is the error of a scan whose stored request cannot be read back. Its
// text leaves out the decoder's, which names the decoder's own terms: that is in
// Cause, for a log.
type OptionsError struct {
	// ScanId is the scan.
	ScanId int64

	// Key is the plugin's key, for the command that starts a new scan.
	Key string

	// Cause is the decoder's error.
	Cause error
}

func (e *OptionsError) Error() string {
	return fmt.Sprintf("the options of scan %d cannot be read back, so it cannot be resumed. "+
		"Run `disco scan start %s` with the options you want", e.ScanId, shellWord(e.Key))
}

// Unwrap returns the decoder's error.
func (e *OptionsError) Unwrap() error { return e.Cause }

// errNoPlaces is the cause of an OptionsError for a scan row that names no places.
var errNoPlaces = errors.New("the scan row names no places")

// Scanner runs the scans of one provider's plugin into one store.
type Scanner struct {
	// Provider is the plugin, through its transport.
	Provider plugin.Provider

	// PluginVersion is the version of the plugin's build, for the scan row and for
	// messages. The contract's descriptor does not hold it, so the one who starts the
	// plugin gives it. Nothing compares it.
	PluginVersion string

	// PluginSHA256 is the SHA-256 of the plugin's executable, in hexadecimal, as the one
	// who starts the plugin read it. A resume is refused when it is not the scan's. A
	// plugin that runs in-process has no executable: its caller gives a value of its
	// own.
	PluginSHA256 string

	// Store is the inventory.
	Store store.Store

	// Now gives the time of the scan row and of the units' runs. It must not be nil.
	Now func() time.Time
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

// Pace is how a resume runs its units where that is not how the scan began. A nil
// field keeps the scan's own value.
type Pace struct {
	// Concurrency is how many units of the resume run at once. Less than one is one.
	Concurrency *int

	// UnitTimeout is how long a unit of the resume may keep the core waiting for its
	// records. Zero, or less, is no time-out.
	UnitTimeout *time.Duration
}

// planned is what the scan row holds of a scan, as JSON: its request, and the places
// that the scan found when it began. A resume plans the scan again from them, so it
// runs the units that the scan planned, and no others.
type planned struct {
	Request Request        `json:"Request"`
	Places  []engine.Place `json:"Places"`
}

// Report is what a scan did.
type Report struct {
	// ScanId is the scan.
	ScanId int64

	// Results holds what became of each unit that the run had, as [engine.Runner.Run]
	// gives them.
	Results []engine.Result
}

// Start runs a new scan. It gives ErrNoPluginSHA256, and does nothing, for a Scanner
// with no PluginSHA256. It discovers and plans the scan before it records the scan,
// so that a request that cannot be scanned leaves no scan row. The row holds the
// request and the places found. Once the scan is
// recorded, its row ends Ended when the engine's run gives no error and Interrupted
// when it gives one, and the Report holds the ScanId also where Start gives an error.
func (s Scanner) Start(ctx context.Context, request Request) (report Report, err error) {
	if s.PluginSHA256 == "" {
		return report, ErrNoPluginSHA256
	}
	descriptor := s.Provider.Descriptor()
	session, err := s.Provider.Open(ctx, request.Options)
	if err != nil {
		return report, fmt.Errorf("open a session of %s: %w", descriptor.ServiceProviderName, err)
	}
	defer func() { err = errors.Join(err, closeSession(session, descriptor)) }()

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
	options, err := json.Marshal(planned{Request: request, Places: places}, durationsAsText())
	if err != nil {
		return report, fmt.Errorf("record the scan's options: %w", err)
	}
	report.ScanId, err = s.Store.BeginScan(ctx, store.NewScan{
		ServiceProviderName: descriptor.ServiceProviderName, PrincipalId: session.Identity().PrincipalId,
		PluginVersion: s.PluginVersion, PluginSHA256: s.PluginSHA256, Options: string(options), Started: s.Now(),
	})
	if err != nil {
		return report, fmt.Errorf("record the scan: %w", err)
	}
	for index := range units {
		units[index].ScanId = report.ScanId
	}
	report.Results, err = s.run(ctx, session, request, report.ScanId, units, nil)
	return report, err
}

// Resume runs again the units of a scan that did not end well, under the scan's own
// ScanId, as [engine.Rest] picks them from the units that the scan planned. It plans
// them again from the places that the scan found when it began, and does not look for
// places again: a place that the provider lists only now is not the scan's.
//
// It changes nothing, and gives an error, when the scan cannot be resumed: one that
// wraps ErrChanged when the provider, the plugin's executable or the principal of the
// session is not what the scan began with, an *OptionsError when the scan's row
// cannot be read back, [store.ErrNoScan] for a scan that the store does not hold, and
// [store.ErrScanRuns] for one that runs. A principal that is empty, in the scan or in
// the session, is taken as changed. For a Scanner with no PluginSHA256 it gives
// ErrNoPluginSHA256.
//
// When no unit is left to run, every unit that the scan planned has ended: a scan that
// had ended is left as it is, and any other is recorded as Ended, and gives up the
// scan locks that it still holds.
//
// The scan runs again with the concurrency and the unit time-out of pace, and with
// those it began with where pace has none. The scan row keeps the values that the scan
// began with. Once the scan runs again,
// its row ends as Start's does, but for a run that ran no unit, such as one that got
// no scan lock: the scan gives up the locks it holds, which the resume had renewed,
// and the row gets back the state and the end that it had just before the resume.
// Its heartbeat stays that of the resume.
//
// Resume picks the units before the scan runs again, so another process that resumes
// the scan and ends in between has its units run once more. The store keeps the row
// of a unit that was complete in the scan.
func (s Scanner) Resume(ctx context.Context, scanId int64, pace Pace) (report Report, err error) {
	report.ScanId = scanId
	if s.PluginSHA256 == "" {
		return report, ErrNoPluginSHA256
	}
	descriptor := s.Provider.Descriptor()
	before, scan, err := s.resumable(ctx, scanId, descriptor, pace)
	if err != nil {
		return report, err
	}
	session, err := s.Provider.Open(ctx, scan.Request.Options)
	if err != nil {
		return report, fmt.Errorf("open a session of %s: %w", descriptor.ServiceProviderName, err)
	}
	defer func() { err = errors.Join(err, closeSession(session, descriptor)) }()

	principal := session.Identity().PrincipalId
	if err = samePrincipal(scanId, before.PrincipalId, principal, descriptor.Key, pace.of(scan.Request), pace); err != nil {
		return report, err
	}
	units, err := s.rest(ctx, descriptor, scanId, scan)
	if err != nil {
		return report, err
	}
	if len(units) == 0 && before.State == store.ScanEnded {
		return report, nil
	}
	was, err := s.Store.ResumeScan(ctx, scanId, s.Now())
	if err != nil {
		return report, refused(scanId, pace, err)
	}
	if len(units) == 0 {
		// Another process may have ended the scan since it was read: its end stays.
		ended := s.Now()
		if was.State == store.ScanEnded {
			ended = was.Ended
		}
		return report, errors.Join(s.release(ctx, scanId), s.end(ctx, scanId, store.ScanEnded, ended))
	}
	report.Results, err = s.run(ctx, session, pace.of(scan.Request), scanId, units, &was)
	return report, err
}

// of returns a request with the concurrency and the unit time-out that a resume was
// given in place of the scan's own.
func (p Pace) of(request Request) Request {
	if p.Concurrency != nil {
		request.Concurrency = *p.Concurrency
	}
	if p.UnitTimeout != nil {
		request.UnitTimeout = *p.UnitTimeout
	}
	return request
}

// refused says why the store refused to resume a scan, and what to do.
func refused(scanId int64, pace Pace, err error) error {
	if errors.Is(err, store.ErrScanRuns) {
		return fmt.Errorf("scan %d runs in another process, or did less than %s ago: %w. "+
			"Wait for it to end, or run `%s` again in %s", scanId, store.StaleAfter,
			store.ErrScanRuns, resumeCommand(scanId, pace), store.StaleAfter)
	}
	return err
}

// samePrincipal gives an error that wraps ErrChanged unless the session's principal is
// the scan's, and neither is empty. pace is what the resume was given, and request is
// the scan's with pace in it: the commands that the error prints run as the resume was
// asked to.
func samePrincipal(scanId int64, began, now, key string, request Request, pace Pace) error {
	switch {
	case began == "":
		return fmt.Errorf("%w: scan %d recorded no principal, so it cannot be resumed. Run `%s` for a new scan",
			ErrChanged, scanId, startCommand(key, request))
	case now == "":
		return fmt.Errorf("%w: the plugin %s names no principal for this session, so scan %d cannot be resumed. "+
			"Run `%s` for a new scan", ErrChanged, key, scanId, startCommand(key, request))
	case now != began:
		return fmt.Errorf("%w: scan %d ran as %s, and you are signed in as %s. "+
			"Sign in as %s and run `%s` again, or run `%s`", ErrChanged, scanId,
			printable(began), printable(now), printable(began), resumeCommand(scanId, pace), startCommand(key, request))
	}
	return nil
}

// resumable reads a scan's row and what it planned, and gives an error when the row's
// provider or plugin executable is not the Scanner's, or the plan cannot be read. The
// start command that an error prints has the pace that the resume was given.
func (s Scanner) resumable(
	ctx context.Context, scanId int64, descriptor plugin.Descriptor, pace Pace,
) (store.Scan, planned, error) {
	var stored planned
	scan, found, err := s.Store.ReadScan(ctx, scanId)
	if err != nil {
		return scan, stored, fmt.Errorf("read scan %d: %w", scanId, err)
	}
	if !found {
		return scan, stored, fmt.Errorf("there is no scan %d in this database: %w", scanId, store.ErrNoScan)
	}
	if scan.ServiceProviderName != descriptor.ServiceProviderName {
		return scan, stored, fmt.Errorf("%w: scan %d is a scan of %s, and the plugin %s scans %s. "+
			"Resume it with the plugin that scans %s", ErrChanged, scanId, scan.ServiceProviderName,
			descriptor.Key, descriptor.ServiceProviderName, scan.ServiceProviderName)
	}
	if err = json.Unmarshal([]byte(scan.Options), &stored, durationsAsText()); err != nil {
		return scan, stored, &OptionsError{ScanId: scanId, Key: descriptor.Key, Cause: err}
	}
	// Start writes the places as a list, empty or not. A row without one would read as
	// a plan of nothing, and the resume would end the scan as if it had run.
	if stored.Places == nil {
		return scan, stored, &OptionsError{ScanId: scanId, Key: descriptor.Key, Cause: errNoPlaces}
	}
	if scan.PluginSHA256 != s.PluginSHA256 {
		return scan, stored, fmt.Errorf("%w: scan %d ran with another build of the plugin %s: "+
			"version %q, whose executable had the SHA-256 %s, and it is version %q with the SHA-256 %s now. Run `%s`",
			ErrChanged, scanId, descriptor.Key, scan.PluginVersion, scan.PluginSHA256, s.PluginVersion, s.PluginSHA256,
			startCommand(descriptor.Key, pace.of(stored.Request)))
	}
	return scan, stored, nil
}

// rest plans a scan again from what it planned and returns the units that a resume
// runs.
func (s Scanner) rest(ctx context.Context, descriptor plugin.Descriptor, scanId int64, scan planned) ([]engine.Unit, error) {
	units, err := engine.Plan(scanId, descriptor, scan.Places, scan.Request.Only)
	if err != nil {
		return nil, fmt.Errorf("plan the scan: %w", err)
	}
	runs, err := s.Store.UnitRuns(ctx, scanId)
	if err != nil {
		return nil, fmt.Errorf("read the units of scan %d: %w", scanId, err)
	}
	if units, err = engine.Rest(units, runs); err != nil {
		return nil, fmt.Errorf("pick the units of scan %d to run again: %w", scanId, err)
	}
	return units, nil
}

// run runs the units of a scan whose row says that it runs, and ends the row: Ended
// when the engine's run gives no error, and Interrupted when it gives one. A resume
// gives the row as it was just before, and a run of a resume that ran no unit gives up
// the scan's locks and ends the row as that was.
func (s Scanner) run(
	ctx context.Context, session plugin.Session, request Request, scanId int64, units []engine.Unit, before *store.Scan,
) ([]engine.Result, error) {
	runner := engine.Runner{
		From: session, Into: s.Store, Now: s.Now, Concurrency: request.Concurrency, UnitTimeout: request.UnitTimeout,
	}
	results, err := runner.Run(ctx, units)
	state, ended := store.ScanEnded, s.Now()
	switch {
	case err == nil:
	case before != nil && ranNothing(results):
		err = fmt.Errorf("scan %d: %w", scanId, err)
		state, ended = before.State, before.Ended
		// The resume renewed the locks that the scan still held. Unlock after the run,
		// which may have taken them.
		err = errors.Join(err, s.release(ctx, scanId))
	default:
		err = fmt.Errorf("scan %d: %w", scanId, err)
		state = store.ScanInterrupted
	}
	return results, errors.Join(err, s.end(ctx, scanId, state, ended))
}

// end records how a scan ended. It does so also when ctx has ended: a scan that was cut
// short ends too.
func (s Scanner) end(ctx context.Context, scanId int64, state store.ScanState, ended time.Time) error {
	if err := s.Store.EndScan(context.WithoutCancel(ctx), scanId, state, ended); err != nil {
		return fmt.Errorf("record that scan %d ended %s: %w", scanId, state, err)
	}
	return nil
}

// ranNothing reports whether no unit of a run ended.
func ranNothing(results []engine.Result) bool {
	for _, result := range results {
		if result.Attempts > 0 {
			return false
		}
	}
	return true
}

// release gives up the scan locks that a scan holds. It does so also when ctx has
// ended.
func (s Scanner) release(ctx context.Context, scanId int64) error {
	return s.Store.Unlock(context.WithoutCancel(ctx), scanId) //nolint:wrapcheck // the store's error names the scan
}

// durationsAsText has a duration stored as Go writes it, such as "1m30s". JSON v2 has
// no default form for a duration, and its format tag is not on by default.
func durationsAsText() json.Options {
	return json.JoinOptions(
		json.WithMarshalers(json.MarshalFunc(func(duration time.Duration) ([]byte, error) {
			return json.Marshal(duration.String())
		})),
		json.WithUnmarshalers(json.UnmarshalFunc(func(text []byte, duration *time.Duration) error {
			var written string
			if err := json.Unmarshal(text, &written); err != nil {
				return fmt.Errorf("read a duration: %w", err)
			}
			parsed, err := time.ParseDuration(written)
			if err != nil {
				return fmt.Errorf("read a duration: %w", err)
			}
			*duration = parsed
			return nil
		})),
	)
}

// closeSession ends a session, and says whose it was when that fails.
func closeSession(session plugin.Session, descriptor plugin.Descriptor) error {
	if err := session.Close(); err != nil {
		return fmt.Errorf("close the session of %s: %w", descriptor.ServiceProviderName, err)
	}
	return nil
}
