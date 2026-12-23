package app_test

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/redact"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
	"github.com/icearp/disco/plugin"
)

// The plugin's build that the tests' scans run with. The fake provider runs in-process,
// so it has no executable to hash: sha256 is a value of the test's own.
const (
	version = "1.0.0"
	sha256  = "9a3f5c7e1b2d4f6a8c0e2b4d6f8a1c3e5b7d9f0a2c4e6b8d1f3a5c7e9b0d2f4a"
)

// twisted is the fake provider with answers that a test changes.
type twisted struct {
	plugin.Provider

	// cancel, when set, is called by each unit, which then ends as cancelled.
	cancel context.CancelFunc

	// regions, when set, are the Regions of the fake Sub Account.
	regions []plugin.Region

	// closing is what Close of each session gives.
	closing error

	// hang has each unit wait until it is cancelled.
	hang bool

	// gathering, when set, has each unit wait for others to run with it.
	gathering *gathering
}

// gathering counts the units that wait together before they collect. Each unit waits,
// for a while, until want units wait with it. A unit stops being counted before it
// collects: the end of one unit's stream and the start of the next can overlap even
// when the units run one at a time. Make it with gather.
type gathering struct {
	mu       sync.Mutex
	want     int
	running  int
	gathered int
	full     chan struct{}
}

// gather returns a gathering of want units.
func gather(want int) *gathering {
	return &gathering{want: want, full: make(chan struct{})}
}

// join has a unit wait until want units wait together, or a second has passed.
func (g *gathering) join() {
	g.mu.Lock()
	g.running++
	if g.running > g.gathered {
		g.gathered = g.running
		if g.gathered == g.want {
			close(g.full)
		}
	}
	g.mu.Unlock()
	select {
	case <-g.full:
	case <-time.After(time.Second):
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.running--
}

func (p twisted) Open(ctx context.Context, opts map[string]string) (plugin.Session, error) {
	session, err := p.Provider.Open(ctx, opts)
	return twistedSession{Session: session, twisted: p}, err
}

type twistedSession struct {
	plugin.Session
	twisted twisted
}

func (s twistedSession) Regions(ctx context.Context, subAccount plugin.SubAccount) ([]plugin.Region, error) {
	if s.twisted.regions != nil {
		return s.twisted.regions, nil
	}
	return s.Session.Regions(ctx, subAccount)
}

func (s twistedSession) Close() error {
	return errors.Join(s.Session.Close(), s.twisted.closing)
}

func (s twistedSession) Collect(ctx context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	if s.twisted.cancel != nil {
		return func(yield func(plugin.Record, error) bool) {
			s.twisted.cancel()
			<-ctx.Done()
			yield(nil, ctx.Err())
		}
	}
	if s.twisted.hang {
		return func(yield func(plugin.Record, error) bool) {
			<-ctx.Done()
			yield(nil, ctx.Err())
		}
	}
	if s.twisted.gathering != nil {
		return func(yield func(plugin.Record, error) bool) {
			s.twisted.gathering.join()
			for record, err := range s.Session.Collect(ctx, unit) {
				if !yield(record, err) {
					return
				}
			}
		}
	}
	return s.Session.Collect(ctx, unit)
}

// played is one test's store and clock.
type played struct {
	t     *testing.T
	store *sqlite.Store

	// redactor is the one that each Scanner gets.
	redactor *redact.Scanner

	mu  sync.Mutex
	now time.Time
}

// play opens a store in a new file.
func play(t *testing.T) *played {
	t.Helper()

	database, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "disco.db"))
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	t.Cleanup(func() {
		if failed := database.Close(); failed != nil {
			t.Errorf("Close gave the error %v", failed)
		}
	})
	redactor, err := redact.NewScanner()
	if err != nil {
		t.Fatalf("NewScanner gave the error %v", err)
	}
	return &played{t: t, store: database, redactor: redactor, now: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}
}

// tick returns a time one second after the last one it returned.
func (p *played) tick() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = p.now.Add(time.Second)
	return p.now
}

// advance moves the clock on.
func (p *played) advance(by time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = p.now.Add(by)
}

// scanner returns a Scanner of the provider, in-process, as the build of the plugin
// whose executable has the SHA-256 given.
func (p *played) scanner(provider plugin.Provider, pluginSHA256 string) app.Scanner {
	p.t.Helper()

	inProcess, hangUp := plugin.InProcess(provider)
	p.t.Cleanup(func() {
		if err := hangUp.Close(); err != nil {
			p.t.Errorf("hanging up gave the error %v", err)
		}
	})
	return app.Scanner{
		Provider: inProcess, PluginVersion: version, PluginSHA256: pluginSHA256, Redactor: p.redactor, Store: p.store, Now: p.tick,
	}
}

// row reads a scan's row.
func (p *played) row(scanId int64) store.Scan {
	p.t.Helper()

	scan, found, err := p.store.ReadScan(p.t.Context(), scanId)
	if err != nil || !found {
		p.t.Fatalf("ReadScan of scan %d gave %v and the error %v", scanId, found, err)
	}
	return scan
}

// outcomes returns each unit of a scan as its outcome and its count of attempts.
func (p *played) outcomes(scanId int64) []string {
	p.t.Helper()

	runs, err := p.store.UnitRuns(p.t.Context(), scanId)
	if err != nil {
		p.t.Fatalf("UnitRuns gave the error %v", err)
	}
	var lines []string
	for _, run := range runs {
		lines = append(lines, fmt.Sprintf("%s %d", run.Outcome, run.Attempts))
	}
	return lines
}

// TestAScan covers "Identity is stored with the scan" in the plugin contract and the
// scan row of "What the use cases leave open" under "Operations" in the design: a scan
// records the provider, the principal, the plugin's version and SHA-256 and, as JSON,
// its request and nothing else, stores what the provider listed, and ends Ended.
func TestAScan(t *testing.T) {
	t.Parallel()

	p := play(t)
	request := app.Request{
		Options: map[string]string{"profile": "test"}, Only: engine.Only{Regions: []string{fakeprovider.RegionId}},
		Concurrency: 3, UnitTimeout: 90 * time.Second,
	}
	report, err := p.scanner(fakeprovider.New(), sha256).Start(t.Context(), request)
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}

	scan := p.row(report.ScanId)
	if scan.ServiceProviderName != "Fake" || scan.PrincipalId != "fake:principal/tester" || scan.PluginVersion != version || scan.PluginSHA256 != sha256 ||
		scan.RulesSHA256 != p.redactor.RulesSHA256() || len(scan.RulesSHA256) != 64 ||
		scan.State != store.ScanEnded || scan.Ended.IsZero() {
		t.Errorf("the scan's row is %+v", scan)
	}
	wantRequest := `{"Options":{"profile":"test"},"Only":{"SubAccounts":[],"Regions":["` + fakeprovider.RegionId +
		`"],"Services":[],"ResourceTypes":[]},"Concurrency":3,"UnitTimeout":"1m30s"}`
	if !sameJSON(t, scan.Options, wantRequest) {
		t.Errorf("the scan's row holds the request as\n%s\nwant\n%s", scan.Options, wantRequest)
	}
	if got := p.outcomes(report.ScanId); len(got) != 1 || got[0] != "Complete 1" {
		t.Errorf("the units ended %v, want [Complete 1]", got)
	}
	if len(report.Results) != 1 || report.Results[0].Ended.Outcome != store.Complete {
		t.Errorf("the report's results are %+v", report.Results)
	}
	thing := fakeprovider.Thing(plugin.Unit{SubAccountId: fakeprovider.SubAccountId, RegionId: fakeprovider.RegionId}, 0)
	if _, found, err := p.store.Current(t.Context(), "Fake", thing.ResourceId); err != nil || !found {
		t.Errorf("Current of %s gave %v and the error %v", thing.ResourceId, found, err)
	}
}

// sameJSON reports whether two JSON texts hold the same value.
func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()

	var gotValue, wantValue any
	if err := json.Unmarshal([]byte(got), &gotValue); err != nil {
		t.Fatalf("%s is no JSON: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("%s is no JSON: %v", want, err)
	}
	return reflect.DeepEqual(gotValue, wantValue)
}

// TestACancelledScan covers "Cancellation" under "Operations" in the design: a scan
// whose context ends while a unit runs is recorded as Interrupted.
func TestACancelledScan(t *testing.T) {
	t.Parallel()

	p := play(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	report, err := p.scanner(twisted{Provider: fakeprovider.New(), cancel: cancel}, sha256).Start(ctx, app.Request{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Start gave the error %v, want one that wraps context.Canceled", err)
	}
	if scan := p.row(report.ScanId); scan.State != store.ScanInterrupted {
		t.Errorf("the cancelled scan's state is %s, want Interrupted", scan.State)
	}
}

// TestThePaceOfAScan covers `--concurrency` and `--unit-timeout` of `scan start` under
// "CLI surface" in the design: a scan runs as many units at once as its request says,
// and cuts a unit that keeps it waiting for longer than the request's unit time-out.
// With no unit time-out, a unit that hangs does so until the scan's context ends.
func TestThePaceOfAScan(t *testing.T) {
	t.Parallel()

	regions := []plugin.Region{{RegionId: fakeprovider.RegionId}, {RegionId: "fake-region-2"}}
	// A unit time-out lets the next unit start while the plugin still runs the last
	// one, so the concurrency is tested without one.
	for name, test := range map[string]struct {
		request  app.Request
		provider twisted

		// together is how many units of a scan that gathers wait together.
		together int

		// cut is true where the units hang until the context of the scan ends.
		cut bool
	}{
		"TwoUnitsAtOnce": {
			request:  app.Request{Concurrency: 2},
			provider: twisted{Provider: fakeprovider.New(), regions: regions, gathering: gather(2)},
			together: 2,
		},
		"OneUnitAtATime": {
			request:  app.Request{Concurrency: 1},
			provider: twisted{Provider: fakeprovider.New(), regions: regions, gathering: gather(2)},
			together: 1,
		},
		"AUnitTimeout": {
			request:  app.Request{UnitTimeout: 20 * time.Millisecond},
			provider: twisted{Provider: fakeprovider.New(), regions: regions, hang: true},
		},
		"NoUnitTimeout": {
			provider: twisted{Provider: fakeprovider.New(), regions: regions, hang: true},
			cut:      true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Without a unit time-out, the units that hang end only with ctx.
			wait := 10 * time.Second
			if test.cut {
				wait = time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			report, err := play(t).scanner(test.provider, sha256).Start(ctx, test.request)
			if test.cut {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("Start gave the error %v, want its units to hang until the context ended", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Start gave the error %v", err)
			}
			if len(report.Results) != 2 {
				t.Errorf("the scan ran %+v, want two units", report.Results)
			}
			if gathering := test.provider.gathering; gathering != nil && gathering.gathered != test.together {
				t.Errorf("at most %d units of the scan waited together, want %d", gathering.gathered, test.together)
			}
		})
	}
}

// TestASessionThatFailsToClose covers "What the use cases leave open" under
// "Operations" in the design: a session that fails to close gives its error with the scan's, and the scan's row
// still says how the scan ended. The transport passes the error on as the contract's
// error of its code, so the test's error is one of those.
func TestASessionThatFailsToClose(t *testing.T) {
	t.Parallel()

	p := play(t)
	closing := fmt.Errorf("%w: the session did not close", plugin.ErrUnavailable)
	report, err := p.scanner(twisted{Provider: fakeprovider.New(), closing: closing}, sha256).Start(t.Context(), app.Request{})
	if !errors.Is(err, plugin.ErrUnavailable) {
		t.Errorf("Start gave the error %v, want one that wraps plugin.ErrUnavailable", err)
	}
	if scan := p.row(report.ScanId); scan.State != store.ScanEnded {
		t.Errorf("the scan's state is %s, want Ended", scan.State)
	}
}

// endless is a store whose EndScan and Unlock fail: the process dies before it records
// the end.
type endless struct {
	store.Store
}

func (endless) EndScan(context.Context, int64, store.ScanState, time.Time) error {
	return errors.New("the process died")
}

// Unlock fails as EndScan does: the scan keeps its locks.
func (endless) Unlock(context.Context, int64) error {
	return errors.New("the process died")
}

// TestAScanWhoseEndWasLost covers "What the use cases leave open" under "Operations"
// in the design: an end that cannot be recorded leaves the row Running, with the locks
// that the scan held, until the next command marks the scan as dead. A scan that
// begins once the heartbeat is stale does that, and takes the locks over.
func TestAScanWhoseEndWasLost(t *testing.T) {
	t.Parallel()

	p := play(t)
	dying := p.scanner(fakeprovider.New(), sha256)
	dying.Store = endless{Store: p.store}
	report, err := dying.Start(t.Context(), app.Request{})
	if err == nil {
		t.Fatal("Start gave no error, want the one of EndScan")
	}
	if scan := p.row(report.ScanId); scan.State != store.ScanRunning {
		t.Errorf("the scan's state is %s, want Running", scan.State)
	}
	var locked *store.LockedError
	if _, err = p.scanner(fakeprovider.New(), sha256).Start(t.Context(), app.Request{}); !errors.As(err, &locked) {
		t.Errorf("a scan before the heartbeat is stale gave the error %v, want a *store.LockedError", err)
	}
	p.advance(store.StaleAfter + time.Minute)

	if _, err = p.scanner(fakeprovider.New(), sha256).Start(t.Context(), app.Request{}); err != nil {
		t.Errorf("a scan after the heartbeat is stale gave the error %v, want none", err)
	}
	if scan := p.row(report.ScanId); scan.State != store.ScanInterrupted {
		t.Errorf("the scan's state is %s after the later scan, want Interrupted", scan.State)
	}
}

// TestAScannerWithNoPluginSHA256 covers "What the use cases leave open" under
// "Operations" in the design: a Scanner that has no SHA-256 of its plugin's executable
// starts no scan, and records none.
func TestAScannerWithNoPluginSHA256(t *testing.T) {
	t.Parallel()

	p := play(t)
	blind := p.scanner(fakeprovider.New(), "")
	if _, err := blind.Start(t.Context(), app.Request{}); !errors.Is(err, app.ErrNoPluginSHA256) {
		t.Errorf("Start gave the error %v, want app.ErrNoPluginSHA256", err)
	}
	if _, found, err := p.store.ReadScan(t.Context(), 1); err != nil || found {
		t.Errorf("ReadScan gave %v and the error %v, want no scan", found, err)
	}
}

// TestAScannerWithNoRedactor covers change rule 6 under "Scan and change semantics" in
// the design: a Scanner that cannot redact starts no scan, and records none.
func TestAScannerWithNoRedactor(t *testing.T) {
	t.Parallel()

	p := play(t)
	bare := p.scanner(fakeprovider.New(), sha256)
	bare.Redactor = nil
	if _, err := bare.Start(t.Context(), app.Request{}); !errors.Is(err, engine.ErrNoRedactor) {
		t.Errorf("Start gave the error %v, want engine.ErrNoRedactor", err)
	}
	if _, found, err := p.store.ReadScan(t.Context(), 1); err != nil || found {
		t.Errorf("ReadScan gave %v and the error %v, want no scan", found, err)
	}
}

// TestARequestThatCannotBeScanned covers "What the use cases leave open" under
// "Operations" in the design: a request that names a Sub Account the provider does
// not have is refused before the scan is recorded, so it leaves no scan row.
func TestARequestThatCannotBeScanned(t *testing.T) {
	t.Parallel()

	p := play(t)
	request := app.Request{Only: engine.Only{SubAccounts: []string{"444455556666"}}}
	if _, err := p.scanner(fakeprovider.New(), sha256).Start(t.Context(), request); !errors.Is(err, engine.ErrNotInScope) {
		t.Errorf("Start gave the error %v, want engine.ErrNotInScope", err)
	}
	if _, found, err := p.store.ReadScan(t.Context(), 1); err != nil || found {
		t.Errorf("ReadScan gave %v and the error %v, want no scan", found, err)
	}
}

// TestAScanOfALockedSubAccount covers "Scan locks" under "Operations" in the design:
// a scan of a Sub Account whose lock another scan holds runs nothing and ends
// Interrupted.
func TestAScanOfALockedSubAccount(t *testing.T) {
	t.Parallel()

	p := play(t)
	other, err := p.store.BeginScan(t.Context(), store.NewScan{ServiceProviderName: "Fake", Options: "{}", Started: p.tick()})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	locked := []store.SubAccount{{ServiceProviderName: "Fake", SubAccountId: fakeprovider.SubAccountId}}
	if err = p.store.Lock(t.Context(), other, locked, p.tick()); err != nil {
		t.Fatalf("Lock gave the error %v", err)
	}

	report, err := p.scanner(fakeprovider.New(), sha256).Start(t.Context(), app.Request{})
	var lockedError *store.LockedError
	if !errors.As(err, &lockedError) || lockedError.ScanId != other {
		t.Errorf("Start gave the error %v, want a *store.LockedError of scan %d", err, other)
	}
	if scan := p.row(report.ScanId); report.ScanId == other || scan.State != store.ScanInterrupted {
		t.Errorf("the refused scan %d has the state %s, want Interrupted", report.ScanId, scan.State)
	}
	if got := p.outcomes(report.ScanId); len(got) != 0 {
		t.Errorf("the refused scan has the units %v, want none", got)
	}
}
