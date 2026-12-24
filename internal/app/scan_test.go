package app_test

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"iter"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/change"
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

	// edit, when set, changes each resource before it is yielded.
	edit func(*plugin.Resource)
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
	if s.twisted.edit != nil {
		return func(yield func(plugin.Record, error) bool) {
			for record, err := range s.Session.Collect(ctx, unit) {
				if resource, is := record.(plugin.Resource); is {
					s.twisted.edit(&resource)
					record = resource
				}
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
	path  string
	store *sqlite.Store

	// redactor is the one that each Scanner gets.
	redactor *redact.Scanner

	mu  sync.Mutex
	now time.Time
}

// play opens a store in a new file.
func play(t *testing.T) *played {
	t.Helper()

	path := filepath.Join(t.TempDir(), "disco.db")
	database, err := sqlite.Open(t.Context(), path)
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
	return &played{t: t, path: path, store: database, redactor: redactor, now: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}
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
	if !errors.Is(report.Also, plugin.ErrUnavailable) || report.Stopped != nil {
		t.Errorf("the report says that %v stopped the scan and %v failed also, want nothing and the session's end", report.Stopped, report.Also)
	}
	if scan := p.row(report.ScanId); scan.State != store.ScanEnded {
		t.Errorf("the scan's state is %s, want Ended", scan.State)
	}
}

// errStore is the fault of a store that fails.
var errStore = errors.New("the store failed")

// endless is a store whose EndScan and Unlock fail: the process dies before it records
// the end.
type endless struct {
	store.Store
}

func (endless) EndScan(context.Context, int64, store.ScanState, time.Time) error {
	return errStore
}

// Unlock fails as EndScan does: the scan keeps its locks.
func (endless) Unlock(context.Context, int64) error {
	return errStore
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
	if report.Also == nil {
		t.Error("the report does not say that the scan's end was not recorded")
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

// TestAScanWaitsForALock covers --wait in "Scan locks", under "Storage and backends" in
// the design: a scan of a locked Sub Account waits, says once which scan it waits for,
// and runs when the lock is free. It has no row before that, so the store does not take
// it for dead while it waits.
func TestAScanWaitsForALock(t *testing.T) {
	t.Parallel()

	p := play(t)
	locked := []store.SubAccount{{ServiceProviderName: "Fake", SubAccountId: fakeprovider.SubAccountId}}
	holder := func() int64 {
		scanId, err := p.store.BeginScan(t.Context(), store.NewScan{ServiceProviderName: "Fake", Options: "{}", Started: p.tick()})
		if err != nil {
			t.Fatalf("BeginScan gave the error %v", err)
		}
		if err = p.store.Lock(t.Context(), scanId, locked, p.tick()); err != nil {
			t.Fatalf("Lock gave the error %v", err)
		}
		return scanId
	}
	first := holder()
	var second int64
	var told []int64
	looks := 0
	scanner := p.scanner(fakeprovider.New(), sha256)
	scanner.Wait = &app.Wait{Every: time.Millisecond, Tell: func(locked app.LockedError) { told = append(told, locked.ScanId) }}
	scanner.Store = looking{p.store, func() {
		looks++
		var err error
		switch looks {
		case 3:
			err = p.store.Unlock(t.Context(), first)
			second = holder()
		case 5:
			// The first takes its lock back, and was named before.
			err = errors.Join(p.store.Unlock(t.Context(), second), p.store.Lock(t.Context(), first, locked, p.tick()))
		case 7:
			err = p.store.Unlock(t.Context(), first)
		}
		if err != nil {
			t.Errorf("Unlock gave the error %v", err)
		}
	}}
	report, err := scanner.Start(t.Context(), app.Request{})
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	if want := []int64{first, second}; !slices.Equal(told, want) || looks != 7 {
		t.Errorf("the scan said that it waits for the scans %v in %d looks, want %v in 7", told, looks, want)
	}
	if scan := p.row(report.ScanId); report.ScanId != second+1 || scan.State != store.ScanEnded {
		t.Errorf("the scan that waited is %d and %s, want %d and Ended", report.ScanId, scan.State, second+1)
	}
}

// looking is a store that calls look before each look at the scan locks.
type looking struct {
	store.Store

	look func()
}

func (l looking) Locked(ctx context.Context, subAccounts []store.SubAccount, now time.Time) error {
	l.look()
	return l.Store.Locked(ctx, subAccounts, now)
}

// TestALockTakenAfterTheWait covers a scan that loses the race for a lock that it saw
// free: it waits again, and the row of its first try stays, as interrupted.
func TestALockTakenAfterTheWait(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanner := p.scanner(fakeprovider.New(), sha256)
	var planned []int64
	scanner.Planned = func(scanId int64, _ int) { planned = append(planned, scanId) }
	scanner.Wait = &app.Wait{Every: time.Millisecond, Tell: func(lock app.LockedError) {
		if err := p.store.Unlock(t.Context(), lock.ScanId); err != nil {
			t.Errorf("Unlock gave the error %v", err)
		}
	}}
	scanner.Store = &overtaken{Store: p.store, by: p.locks}
	report, err := scanner.Start(t.Context(), app.Request{})
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	if scan := p.row(report.ScanId); report.ScanId != 3 || scan.State != store.ScanEnded {
		t.Errorf("the scan is %d and %s, want 3 and Ended", report.ScanId, scan.State)
	}
	if scan := p.row(1); scan.State != store.ScanInterrupted {
		t.Errorf("the first try is %s, want Interrupted", scan.State)
	}
	if want := []int64{1, 3}; !slices.Equal(planned, want) {
		t.Errorf("Planned was given the scans %v, want %v", planned, want)
	}
}

// locks begins another scan, which takes the lock of the Sub Account and keeps it.
func (p *played) locks() {
	p.t.Helper()

	other, err := p.store.BeginScan(p.t.Context(), store.NewScan{ServiceProviderName: "Fake", Options: "{}", Started: p.tick()})
	if err != nil {
		p.t.Fatalf("BeginScan gave the error %v", err)
	}
	locked := []store.SubAccount{{ServiceProviderName: "Fake", SubAccountId: fakeprovider.SubAccountId}}
	if err := p.store.Lock(p.t.Context(), other, locked, p.tick()); err != nil {
		p.t.Fatalf("Lock gave the error %v", err)
	}
}

// overtaken is a store that has another scan do something before the first Lock.
type overtaken struct {
	store.Store

	by func()
}

func (o *overtaken) Lock(ctx context.Context, scanId int64, subAccounts []store.SubAccount, now time.Time) error {
	if by := o.by; by != nil {
		o.by = nil
		by()
	}
	return o.Store.Lock(ctx, scanId, subAccounts, now)
}

// The scan that takes the lock first can also have ended by the time the other asks for
// it. What it wrote then keeps the other's row from writing, because that row is older,
// so the scan needs a new one.
func TestAScanThatIsOvertakenAfterTheWait(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanner := p.scanner(fakeprovider.New(), sha256)
	scanner.Wait = &app.Wait{Every: time.Millisecond, Tell: func(app.LockedError) {}}
	scanner.Store = &overtaken{Store: p.store, by: func() {
		if _, err := p.scanner(fakeprovider.New(), sha256).Start(t.Context(), app.Request{}); err != nil {
			t.Errorf("the scan that overtakes gave the error %v", err)
		}
	}}
	report, err := scanner.Start(t.Context(), app.Request{})
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	if scan := p.row(report.ScanId); report.ScanId != 3 || scan.State != store.ScanEnded {
		t.Errorf("the scan is %d and %s, want 3 and Ended", report.ScanId, scan.State)
	}
}

// A scan that lost its lock, waits again and is then interrupted has left a row, and
// reports it.
func TestAWaitThatIsGivenUpAfterALostLock(t *testing.T) {
	t.Parallel()

	p := play(t)
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	scanner := p.scanner(fakeprovider.New(), sha256)
	scanner.Wait = &app.Wait{Every: time.Hour, Tell: func(app.LockedError) { giveUp() }}
	scanner.Store = &overtaken{Store: p.store, by: p.locks}
	report, err := scanner.Start(ctx, app.Request{})
	if !errors.Is(err, context.Canceled) || !errors.Is(report.Stopped, context.Canceled) {
		t.Errorf("Start gave the error %v, and the scan was stopped by %v, want context.Canceled for both", err, report.Stopped)
	}
	if scan := p.row(1); report.ScanId != 1 || scan.State != store.ScanInterrupted {
		t.Errorf("the report is of the scan %d, and the row of scan 1 is %s; want 1 and Interrupted", report.ScanId, scan.State)
	}
}

// The same for an interrupt that comes after the second wait, as the scan is recorded
// again.
func TestAnInterruptAsAScanIsRecordedAgain(t *testing.T) {
	t.Parallel()

	p := play(t)
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	scanner := p.scanner(fakeprovider.New(), sha256)
	scanner.Wait = &app.Wait{Every: time.Millisecond, Tell: func(app.LockedError) {}}
	overtakes := &overtaken{Store: p.store, by: func() {
		if _, err := p.scanner(fakeprovider.New(), sha256).Start(t.Context(), app.Request{}); err != nil {
			t.Errorf("the scan that overtakes gave the error %v", err)
		}
	}}
	begun := 0
	scanner.Store = beginning{overtakes, func() {
		if begun++; begun == 2 {
			giveUp()
		}
	}}
	report, err := scanner.Start(ctx, app.Request{})
	if !errors.Is(err, context.Canceled) || !errors.Is(report.Stopped, context.Canceled) || report.ScanId != 1 {
		t.Errorf("Start gave the scan %d and the error %v, want 1 and context.Canceled", report.ScanId, err)
	}
}

// beginning is a store that calls begins before each scan is recorded.
type beginning struct {
	store.Store

	begins func()
}

func (b beginning) BeginScan(ctx context.Context, scan store.NewScan) (int64, error) {
	b.begins()
	return b.Store.BeginScan(ctx, scan)
}

// The changes of a scan are in the store when the count of them fails, so its row says
// that it ended, and Start still says that the count is missing.
func TestACountThatFails(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanner := p.scanner(fakeprovider.New(), sha256)
	scanner.Store = uncounted{p.store}
	report, err := scanner.Start(t.Context(), app.Request{})
	if !errors.Is(err, errStore) {
		t.Errorf("Start gave the error %v, want errStore", err)
	}
	if !errors.Is(report.Also, errStore) || !report.Summary().Uncounted {
		t.Errorf("the report says that %v failed also, and its summary that the changes are uncounted: %t", report.Also, report.Summary().Uncounted)
	}
	if scan := p.row(report.ScanId); scan.State != store.ScanEnded {
		t.Errorf("the scan is %s, want Ended", scan.State)
	}
	scanner.Wait = &app.Wait{Every: time.Millisecond, Tell: func(app.LockedError) {}}
	scanner.Store = uncounted{&overtaken{Store: p.store, by: p.locks}}
	if _, err := scanner.Start(t.Context(), app.Request{}); !errors.Is(err, errStore) {
		t.Errorf("Start of a scan that lost its lock gave the error %v, want errStore", err)
	}
	// The scans so far: the one that ended, the try and the one that holds the lock.
	if _, found, err := p.store.ReadScan(t.Context(), 4); err != nil || found {
		t.Errorf("the scan was tried again: %t, with the error %v", found, err)
	}
}

// uncounted is a store that cannot count changes.
type uncounted struct{ store.Store }

func (uncounted) CountChanges(context.Context, int64) (map[change.Type]int, error) {
	return nil, errStore
}

// A try that lost its lock and whose end could not be recorded has left a row that says
// it runs, so the scan ends with that error, and does not go on as if nothing was wrong.
func TestALockTakenAfterTheWaitAndAnEndThatWasLost(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanner := p.scanner(fakeprovider.New(), sha256)
	scanner.Wait = &app.Wait{Every: time.Millisecond, Tell: func(app.LockedError) {}}
	scanner.Store = endless{&overtaken{Store: p.store, by: p.locks}}
	if _, err := scanner.Start(t.Context(), app.Request{}); !errors.Is(err, errStore) {
		t.Errorf("Start gave the error %v, want errStore", err)
	}
	if scan := p.row(1); scan.State != store.ScanRunning {
		t.Errorf("the first try is %s, want Running", scan.State)
	}
	if _, found, err := p.store.ReadScan(t.Context(), 3); err != nil || found {
		t.Errorf("the scan was tried again: %t, with the error %v", found, err)
	}
}

// TestAWaitThatIsGivenUp covers an interrupt while a scan waits: it ends with the
// context's error, and leaves no row.
func TestAWaitThatIsGivenUp(t *testing.T) {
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
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	scanner := p.scanner(fakeprovider.New(), sha256)
	scanner.Wait = &app.Wait{Every: time.Hour, Tell: func(app.LockedError) { giveUp() }}
	if _, err := scanner.Start(ctx, app.Request{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Start gave the error %v, want context.Canceled", err)
	}
	if _, found, err := p.store.ReadScan(t.Context(), other+1); err != nil || found {
		t.Errorf("a scan that gave up its wait has a row: %t, with the error %v", found, err)
	}
}

// TestWhatAScanTells covers the progress of a scan, under "TUI", and the summary at its
// end: how many units it has, before the first ends; each unit's end; and the changes.
func TestWhatAScanTells(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanner := p.scanner(fakeprovider.New(), sha256)
	var told []string
	scanner.Planned = func(scanId int64, units int) { told = append(told, fmt.Sprintf("scan %d has %d", scanId, units)) }
	scanner.Settled = func(result app.Result) {
		told = append(told, fmt.Sprintf("%s %d", result.Ended.Outcome, result.Ended.Records))
	}
	report, err := scanner.Start(t.Context(), app.Request{Options: map[string]string{fakeprovider.RegionsOption: "2", fakeprovider.ThingsOption: "3"}})
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}
	if want := []string{"scan 1 has 2", "Complete 3", "Complete 3"}; !slices.Equal(told, want) {
		t.Errorf("the scan told %q, want %q", told, want)
	}
	if want := map[change.Type]int{change.Discovered: 6}; !maps.Equal(report.Changes, want) {
		t.Errorf("the report counts the changes %v, want %v", report.Changes, want)
	}
	if scan := p.row(report.ScanId); !report.Began.Equal(scan.Started) || !report.Ended.Equal(scan.Ended) {
		t.Errorf("the report has the times %s and %s, and the row %s and %s", report.Began, report.Ended, scan.Started, scan.Ended)
	}
}

// The summary of a scan that was cut short counts what the scan logged before: the
// count is read after the scan's context has ended.
func TestTheReportOfAScanThatWasCutShort(t *testing.T) {
	t.Parallel()

	p := play(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scanner := p.scanner(fakeprovider.New(), sha256)
	settled := 0
	scanner.Settled = func(app.Result) {
		settled++
		cancel()
	}
	report, err := scanner.Start(ctx, app.Request{Options: map[string]string{fakeprovider.RegionsOption: "2"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Start gave the error %v, want one that wraps context.Canceled", err)
	}
	if want := map[change.Type]int{change.Discovered: fakeprovider.ThingCount}; !maps.Equal(report.Changes, want) {
		t.Errorf("the report counts the changes %v, want %v", report.Changes, want)
	}
	if settled != 1 || len(report.Results) != 2 || report.Results[1].Ended.Outcome != "" {
		t.Errorf("%d units were settled, and the results are %+v; want one settled and the other with no outcome", settled, report.Results)
	}
}
