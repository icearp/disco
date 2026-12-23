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
// executable: a scan's row records which build of the plugin ran the scan.
var ErrNoPluginSHA256 = errors.New("the scanner has no SHA-256 of the plugin's executable")

// Redactor is the engine's redactor, and tells its rules from any other for the scan
// row, as [redact.Scanner] does.
type Redactor interface {
	engine.Redactor

	// RulesSHA256 is a SHA-256 in hexadecimal.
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
	// ScanId is the scan.
	ScanId int64

	// Results holds what became of each unit that the run had, as [engine.Runner.Run]
	// gives them.
	Results []engine.Result
}

// Start runs a new scan. It gives ErrNoPluginSHA256, and does nothing, for a Scanner
// with no PluginSHA256, and engine.ErrNoRedactor for one with no Redactor. It discovers
// and plans the scan before it records the scan, so that a request that cannot be
// scanned leaves no scan row. The row holds the request. Once the scan is recorded, its
// row ends Ended when the engine's run gives no error and Interrupted when it gives
// one, and the Report holds the ScanId also where Start gives an error.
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
	options, err := json.Marshal(request, durationsAsText())
	if err != nil {
		return report, fmt.Errorf("record the scan's options: %w", err)
	}
	report.ScanId, err = s.Store.BeginScan(ctx, store.NewScan{
		ServiceProviderName: descriptor.ServiceProviderName, PrincipalId: session.Identity().PrincipalId,
		PluginVersion: s.PluginVersion, PluginSHA256: s.PluginSHA256, RulesSHA256: s.Redactor.RulesSHA256(), Options: string(options), Started: s.Now(),
	})
	if err != nil {
		return report, fmt.Errorf("record the scan: %w", err)
	}
	for index := range units {
		units[index].ScanId = report.ScanId
	}
	report.Results, err = s.run(ctx, session, request, report.ScanId, units)
	return report, err
}

// run runs the units of a scan whose row says that it runs, and ends the row: Ended
// when the engine's run gives no error, and Interrupted when it gives one.
func (s Scanner) run(
	ctx context.Context, session plugin.Session, request Request, scanId int64, units []engine.Unit,
) ([]engine.Result, error) {
	runner := engine.Runner{
		From: session, Redactor: s.Redactor, Into: s.Store, Now: s.Now, Concurrency: request.Concurrency, UnitTimeout: request.UnitTimeout,
	}
	results, err := runner.Run(ctx, units)
	state := store.ScanEnded
	if err != nil {
		err = fmt.Errorf("scan %d: %w", scanId, err)
		state = store.ScanInterrupted
	}
	return results, errors.Join(err, s.end(ctx, scanId, state, s.Now()))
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
