package app_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/engine"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
	"github.com/icearp/disco/plugin"
)

// planned is the scan row's JSON of a scan of the fake provider's one Sub Account and
// one Region, as Start records it.
const planned = `{"Request": {"Only": {}}, "Places": [{"PartitionId": "fake", "SubAccountId": "` +
	fakeprovider.SubAccountId + `", "Regions": ["` + fakeprovider.RegionId + `"]}]}`

// The plugin's build that the tests' scans run with. The fake provider runs in-process,
// so it has no executable to hash: sha256 is a value of the test's own.
const (
	version = "1.0.0"
	sha256  = "9a3f5c7e1b2d4f6a8c0e2b4d6f8a1c3e5b7d9f0a2c4e6b8d1f3a5c7e9b0d2f4a"
)

// twisted is the fake provider with answers that a test changes.
type twisted struct {
	plugin.Provider

	// name, when set, is the provider's ServiceProviderName.
	name string

	// other adds a collector to the catalog, whose units the fake provider ends as
	// unsupported.
	other bool

	// principal, when set, is the PrincipalId of each session.
	principal string

	// failing, when set, ends each unit's stream.
	failing error

	// cancel, when set, is called by each unit, which then ends as cancelled.
	cancel context.CancelFunc

	// regions, when set, are the Regions of the fake Sub Account.
	regions []plugin.Region

	// opened, when set, gets the options of each Open.
	opened *[]map[string]string

	// closing is what Close of each session gives.
	closing error

	// anonymous gives each session an empty PrincipalId.
	anonymous bool

	// hang has each unit wait until it is cancelled.
	hang bool

	// gathering, when set, has each unit wait for others to run with it.
	gathering *gathering

	// opening, when set, is called by each Open, as another process would act just
	// then.
	opening func()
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

func (p twisted) Descriptor() plugin.Descriptor {
	descriptor := p.Provider.Descriptor()
	if p.name != "" {
		descriptor.ServiceProviderName = p.name
	}
	if p.other {
		other := descriptor.Collectors[0]
		other.CollectorId, other.ApiService, other.ServiceName = "fake.other", "other", "Other Things"
		other.ResourceTypes, other.Replacement = []string{"Fake::Other"}, map[string]string{"Fake::Other": "None"}
		descriptor.Collectors = append(descriptor.Collectors, other)
	}
	return descriptor
}

func (p twisted) Open(ctx context.Context, opts map[string]string) (plugin.Session, error) {
	if p.opening != nil {
		p.opening()
	}
	if p.opened != nil {
		*p.opened = append(*p.opened, opts)
	}
	session, err := p.Provider.Open(ctx, opts)
	return twistedSession{Session: session, twisted: p}, err
}

type twistedSession struct {
	plugin.Session
	twisted twisted
}

func (s twistedSession) Identity() plugin.Identity {
	identity := s.Session.Identity()
	if s.twisted.principal != "" {
		identity.PrincipalId = s.twisted.principal
	}
	if s.twisted.anonymous {
		identity.PrincipalId = ""
	}
	return identity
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
	if s.twisted.failing != nil {
		return func(yield func(plugin.Record, error) bool) { yield(nil, s.twisted.failing) }
	}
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
		if err := database.Close(); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	})
	return &played{t: t, store: database, now: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}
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

// died begins a scan as a process would that then dies before it takes a lock.
func (p *played) died() int64 {
	p.t.Helper()

	scanId, err := p.store.BeginScan(p.t.Context(), store.NewScan{
		ServiceProviderName: "Fake", PrincipalId: "fake:principal/tester", PluginVersion: version, PluginSHA256: sha256,
		Options: planned, Started: p.tick(),
	})
	if err != nil {
		p.t.Fatalf("BeginScan gave the error %v", err)
	}
	return scanId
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
		Provider: inProcess, PluginVersion: version, PluginSHA256: pluginSHA256, Store: p.store, Now: p.tick,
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

// interrupted runs a scan whose one unit ends with expired credentials.
func (p *played) interrupted() int64 {
	p.t.Helper()

	failing := twisted{Provider: fakeprovider.New(), failing: plugin.ErrCredentialsExpired}
	report, err := p.scanner(failing, sha256).Start(p.t.Context(), app.Request{})
	if !errors.Is(err, plugin.ErrCredentialsExpired) {
		p.t.Fatalf("Start gave the error %v, want one that wraps plugin.ErrCredentialsExpired", err)
	}
	return report.ScanId
}

// failed runs a scan whose one unit fails twice, which ends Ended.
func (p *played) failed() int64 {
	p.t.Helper()

	failing := twisted{Provider: fakeprovider.New(), failing: plugin.ErrThrottled}
	report, err := p.scanner(failing, sha256).Start(p.t.Context(), app.Request{})
	if err != nil {
		p.t.Fatalf("Start gave the error %v", err)
	}
	if scan := p.row(report.ScanId); scan.State != store.ScanEnded {
		p.t.Fatalf("the scan of a unit that failed has the state %s, want Ended", scan.State)
	}
	return report.ScanId
}

// TestAScan covers "Identity is stored with the scan" in the plugin contract and
// "Scan resume" under "Operations" in the design: a scan records the provider, the
// principal, the plugin's version and its request, stores what the provider listed,
// and ends Ended.
func TestAScan(t *testing.T) {
	t.Parallel()

	p := play(t)
	request := app.Request{Options: map[string]string{"profile": "test"}, Only: engine.Only{Regions: []string{fakeprovider.RegionId}}}
	report, err := p.scanner(fakeprovider.New(), sha256).Start(t.Context(), request)
	if err != nil {
		t.Fatalf("Start gave the error %v", err)
	}

	scan := p.row(report.ScanId)
	if scan.ServiceProviderName != "Fake" || scan.PrincipalId != "fake:principal/tester" || scan.PluginVersion != version || scan.PluginSHA256 != sha256 ||
		scan.State != store.ScanEnded || scan.Ended.IsZero() {
		t.Errorf("the scan's row is %+v", scan)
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

// TestAResumedScan covers "Scan resume" and "Expired credentials" under "Operations"
// in the design: a scan that expired credentials stopped ends Interrupted, and a
// resume under the same principal and plugin version runs its unit again, under the
// same ScanId, with the scan's own request, and ends Ended.
func TestAResumedScan(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanId := p.interrupted()
	if scan := p.row(scanId); scan.State != store.ScanInterrupted {
		t.Fatalf("the stopped scan's state is %s, want Interrupted", scan.State)
	}

	report, err := p.scanner(fakeprovider.New(), sha256).Resume(t.Context(), scanId, app.Pace{})
	if err != nil {
		t.Fatalf("Resume gave the error %v", err)
	}
	if report.ScanId != scanId || len(report.Results) != 1 || report.Results[0].Ended.Outcome != store.Complete {
		t.Errorf("the report is %+v", report)
	}
	if scan := p.row(scanId); scan.State != store.ScanEnded {
		t.Errorf("the resumed scan's state is %s, want Ended", scan.State)
	}
	if got := p.outcomes(scanId); len(got) != 1 || got[0] != "Complete 2" {
		t.Errorf("the units ended %v, want [Complete 2]", got)
	}

	// A scan with nothing left to run is left as it is.
	before := p.row(scanId)
	if report, err = p.scanner(fakeprovider.New(), sha256).Resume(t.Context(), scanId, app.Pace{}); err != nil || len(report.Results) != 0 {
		t.Errorf("a second Resume gave %d results and the error %v, want none and no error", len(report.Results), err)
	}
	if after := p.row(scanId); after != before {
		t.Errorf("the scan's row is\n%+v\nafter a resume with nothing to run, and was\n%+v", after, before)
	}
}

// TestAResumeThatGetsNoLock covers "Scan resume" and "Scan locks" under "Operations"
// in the design: a resume of a scan whose Sub Account a later scan has written gets
// no lock and runs nothing, and the scan's row keeps the state and the end it had,
// for a scan that was interrupted and for one that ended. A scan whose process died,
// and which the row still says runs, ends Interrupted at its last heartbeat, as the
// store marks such a scan.
func TestAResumeThatGetsNoLock(t *testing.T) {
	t.Parallel()

	for name, began := range map[string]func(*played) int64{
		"AnInterruptedScan":     (*played).interrupted,
		"AnEndedScan":           (*played).failed,
		"AScanWhoseProcessDied": (*played).died,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			scanId := began(p)
			before := p.row(scanId)
			if _, err := p.scanner(fakeprovider.New(), sha256).Start(t.Context(), app.Request{}); err != nil {
				t.Fatalf("Start of the later scan gave the error %v", err)
			}
			p.advance(store.StaleAfter + time.Minute)
			if before.State == store.ScanRunning {
				before.State, before.Ended = store.ScanInterrupted, before.Heartbeat
			}

			report, err := p.scanner(fakeprovider.New(), sha256).Resume(t.Context(), scanId, app.Pace{})
			if !errors.Is(err, store.ErrSuperseded) {
				t.Errorf("Resume gave the error %v, want store.ErrSuperseded", err)
			}
			if len(report.Results) != 1 || report.Results[0].Attempts != 0 {
				t.Errorf("the resume ran %+v, want one unit and no attempt", report.Results)
			}
			if after := p.row(scanId); after.State != before.State || !after.Ended.Equal(before.Ended) {
				t.Errorf("the scan's row is\n%+v\nafter the resume, and was\n%+v", after, before)
			}
		})
	}
}

// TestAResumeThatStopsAgain covers "Scan resume" and "Expired credentials" under
// "Operations" in the design: a resume that runs a unit and is stopped again ends the
// scan Interrupted once more, at the end of the resume.
func TestAResumeThatStopsAgain(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanId := p.interrupted()
	before := p.row(scanId)

	failing := twisted{Provider: fakeprovider.New(), failing: plugin.ErrCredentialsExpired}
	report, err := p.scanner(failing, sha256).Resume(t.Context(), scanId, app.Pace{})
	if !errors.Is(err, plugin.ErrCredentialsExpired) {
		t.Errorf("Resume gave the error %v, want one that wraps plugin.ErrCredentialsExpired", err)
	}
	if len(report.Results) != 1 || report.Results[0].Attempts != 1 {
		t.Errorf("the resume ran %+v, want one unit, once", report.Results)
	}
	if after := p.row(scanId); after.State != store.ScanInterrupted || !after.Ended.After(before.Ended) {
		t.Errorf("the scan's row is\n%+v\nafter the resume, and was\n%+v; want Interrupted at a later end", after, before)
	}
}

// TestACancelledScan covers "Cancellation" under "Operations" in the design: a scan
// whose context ends while a unit runs is recorded as Interrupted, so that `scan
// resume` picks it up.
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

// TestAResumeOfANarrowedScan covers "Scan resume" under "Operations" in the design: a
// resume opens its session with the provider options that the scan began with, and
// covers only what the scan was narrowed to, by Region and by service.
func TestAResumeOfANarrowedScan(t *testing.T) {
	t.Parallel()

	p := play(t)
	regions := []plugin.Region{{RegionId: fakeprovider.RegionId}, {RegionId: "fake-region-2"}}
	var opened []map[string]string
	request := app.Request{
		Options: map[string]string{"profile": "test"},
		Only:    engine.Only{Regions: []string{"fake-region-2"}, Services: []string{"fake"}},
	}
	stopping := twisted{Provider: fakeprovider.New(), other: true, failing: plugin.ErrCredentialsExpired, regions: regions, opened: &opened}
	report, err := p.scanner(stopping, sha256).Start(t.Context(), request)
	if !errors.Is(err, plugin.ErrCredentialsExpired) {
		t.Fatalf("Start gave the error %v, want one that wraps plugin.ErrCredentialsExpired", err)
	}
	if len(report.Results) != 1 || report.Results[0].Unit.Collector.CollectorId != fakeprovider.Things {
		t.Errorf("the scan planned %+v, want the one unit of %s", report.Results, fakeprovider.Things)
	}

	again := twisted{Provider: fakeprovider.New(), other: true, regions: regions, opened: &opened}
	resumed, err := p.scanner(again, sha256).Resume(t.Context(), report.ScanId, app.Pace{})
	if err != nil {
		t.Fatalf("Resume gave the error %v", err)
	}
	if len(resumed.Results) != 1 || resumed.Results[0].Unit.RegionId != "fake-region-2" ||
		resumed.Results[0].Unit.Collector.CollectorId != fakeprovider.Things {
		t.Errorf("the resume ran %+v, want the one unit of %s in fake-region-2", resumed.Results, fakeprovider.Things)
	}
	if len(opened) != 2 || opened[1]["profile"] != "test" || len(opened[1]) != 1 {
		t.Errorf("the sessions were opened with %v, want the scan's options twice", opened)
	}
}

// TestASessionThatFailsToClose covers "Scan resume" under "Operations" in the design:
// a session that fails to close gives its error with the scan's, and the scan's row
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

	scanId := p.interrupted()
	if _, err = p.scanner(twisted{Provider: fakeprovider.New(), closing: closing}, sha256).Resume(t.Context(), scanId, app.Pace{}); !errors.Is(err, plugin.ErrUnavailable) {
		t.Errorf("Resume gave the error %v, want one that wraps plugin.ErrUnavailable", err)
	}
	if scan := p.row(scanId); scan.State != store.ScanEnded {
		t.Errorf("the resumed scan's state is %s, want Ended", scan.State)
	}
}

// TestAResumeWithNoPrincipal covers "Scan resume" under "Operations" in the design: a
// scan that began with no principal cannot be resumed, because the core cannot tell
// that the principal is the same. The printed principal has no control characters.
func TestAResumeWithNoPrincipal(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ began, now bool }{
		"NoneInTheScan":    {began: false, now: true},
		"NoneInTheSession": {began: true, now: false},
		"NoneInEither":     {began: false, now: false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			beginning := twisted{Provider: fakeprovider.New(), anonymous: !test.began, failing: plugin.ErrCredentialsExpired}
			report, err := p.scanner(beginning, sha256).Start(t.Context(), app.Request{})
			if !errors.Is(err, plugin.ErrCredentialsExpired) {
				t.Fatalf("Start gave the error %v, want one that wraps plugin.ErrCredentialsExpired", err)
			}
			resuming := twisted{Provider: fakeprovider.New(), anonymous: !test.now}
			_, err = p.scanner(resuming, sha256).Resume(t.Context(), report.ScanId, app.Pace{})
			if !errors.Is(err, app.ErrChanged) {
				t.Errorf("Resume gave the error %v, want app.ErrChanged", err)
			}
			// Signing in again cannot help, so the message does not say to resume.
			if err != nil && strings.Contains(err.Error(), "scan resume") {
				t.Errorf("Resume gave the error %q, which prints `scan resume`", err)
			}
		})
	}

	t.Run("APrincipalWithControlCharacters", func(t *testing.T) {
		t.Parallel()

		p := play(t)
		scanId := p.interrupted()
		escaping := twisted{Provider: fakeprovider.New(), principal: "fake:principal/\x1b[2J\u009bother"}
		_, err := p.scanner(escaping, sha256).Resume(t.Context(), scanId, app.Pace{})
		if err == nil || strings.ContainsFunc(err.Error(), unicode.IsControl) {
			t.Errorf("Resume gave the error %q, want one with no control characters", err)
		}
	})
}

// TestThePaceOfAResume covers "Long scans resume" under "CLI surface" in the design: a resume
// runs with the concurrency and the unit time-out that it is given, whatever the scan
// began with, and with those that the scan began with where it is given none. A unit
// time-out of zero is none, also for a resume of a scan that began with one.
func TestThePaceOfAResume(t *testing.T) {
	t.Parallel()

	regions := []plugin.Region{{RegionId: fakeprovider.RegionId}, {RegionId: "fake-region-2"}}
	// A unit time-out lets the next unit start while the plugin still runs the last
	// one, so the concurrency is tested without one.
	one, two, none, short := 1, 2, time.Duration(0), 20*time.Millisecond
	for name, test := range map[string]struct {
		paced   app.Request
		pace    app.Pace
		resumed twisted

		// together is how many units of a resume that gathers wait together.
		together int

		// cut is true where the units hang until the context of the resume ends.
		cut bool
	}{
		"TheConcurrencyOfTheScan": {
			paced:    app.Request{Concurrency: 2},
			resumed:  twisted{Provider: fakeprovider.New(), regions: regions, gathering: gather(2)},
			together: 2,
		},
		"TheUnitTimeoutOfTheScan": {
			paced:   app.Request{UnitTimeout: short},
			resumed: twisted{Provider: fakeprovider.New(), regions: regions, hang: true},
		},
		"AHigherConcurrencyOfItsOwn": {
			paced:    app.Request{Concurrency: 1},
			pace:     app.Pace{Concurrency: &two},
			resumed:  twisted{Provider: fakeprovider.New(), regions: regions, gathering: gather(2)},
			together: 2,
		},
		"ALowerConcurrencyOfItsOwn": {
			paced:    app.Request{Concurrency: 2},
			pace:     app.Pace{Concurrency: &one},
			resumed:  twisted{Provider: fakeprovider.New(), regions: regions, gathering: gather(2)},
			together: 1,
		},
		"AUnitTimeoutOfItsOwn": {
			paced:   app.Request{UnitTimeout: time.Hour},
			pace:    app.Pace{UnitTimeout: &short},
			resumed: twisted{Provider: fakeprovider.New(), regions: regions, hang: true},
		},
		"NoUnitTimeoutOfItsOwn": {
			paced:   app.Request{UnitTimeout: short},
			pace:    app.Pace{UnitTimeout: &none},
			resumed: twisted{Provider: fakeprovider.New(), regions: regions, hang: true},
			cut:     true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			stopping := twisted{Provider: fakeprovider.New(), regions: regions, failing: plugin.ErrCredentialsExpired}
			report, err := p.scanner(stopping, sha256).Start(t.Context(), test.paced)
			if !errors.Is(err, plugin.ErrCredentialsExpired) {
				t.Fatalf("Start gave the error %v, want one that wraps plugin.ErrCredentialsExpired", err)
			}

			// Without a unit time-out, the units that hang end only with ctx.
			wait := 10 * time.Second
			if test.cut {
				wait = time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			again, err := p.scanner(test.resumed, sha256).Resume(ctx, report.ScanId, test.pace)
			if test.cut {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("Resume gave the error %v, want its units to hang until the context ended", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resume gave the error %v", err)
			}
			if len(again.Results) != 2 {
				t.Errorf("the resume ran %+v, want two units", again.Results)
			}
			if gathering := test.resumed.gathering; gathering != nil && gathering.gathered != test.together {
				t.Errorf("at most %d units of the resume waited together, want %d", gathering.gathered, test.together)
			}
		})
	}
}

// TestAResumeDoesNotStoreItsPace covers "Long scans resume" under "CLI surface" in the
// design: the concurrency and the unit time-out that one resume is given are for that
// resume alone. The scan began with neither, so the next resume, which is given none,
// runs one unit at a time, and its units that hang do so until its context ends.
func TestAResumeDoesNotStoreItsPace(t *testing.T) {
	t.Parallel()

	regions := []plugin.Region{{RegionId: fakeprovider.RegionId}, {RegionId: "fake-region-2"}}
	stopping := twisted{Provider: fakeprovider.New(), regions: regions, failing: plugin.ErrCredentialsExpired}
	// interrupted starts a scan of two units and resumes it once with pace. Both runs
	// end with neither unit complete.
	interrupted := func(t *testing.T, p *played, pace app.Pace) int64 {
		t.Helper()
		report, err := p.scanner(stopping, sha256).Start(t.Context(), app.Request{})
		if !errors.Is(err, plugin.ErrCredentialsExpired) {
			t.Fatalf("Start gave the error %v, want one that wraps plugin.ErrCredentialsExpired", err)
		}
		if _, err = p.scanner(stopping, sha256).Resume(t.Context(), report.ScanId, pace); !errors.Is(err, plugin.ErrCredentialsExpired) {
			t.Fatalf("the resume with its own pace gave the error %v, want one that wraps plugin.ErrCredentialsExpired", err)
		}
		return report.ScanId
	}

	t.Run("TheConcurrency", func(t *testing.T) {
		t.Parallel()

		p, two := play(t), 2
		scanId := interrupted(t, p, app.Pace{Concurrency: &two})
		gathering := twisted{Provider: fakeprovider.New(), regions: regions, gathering: gather(2)}
		again, err := p.scanner(gathering, sha256).Resume(t.Context(), scanId, app.Pace{})
		if err != nil || len(again.Results) != 2 {
			t.Fatalf("the resume with no concurrency ran %+v and gave the error %v, want two units and none", again.Results, err)
		}
		if gathered := gathering.gathering.gathered; gathered != 1 {
			t.Errorf("at most %d units of the resume waited together, want 1", gathered)
		}
	})

	t.Run("TheUnitTimeout", func(t *testing.T) {
		t.Parallel()

		p, short := play(t), 20*time.Millisecond
		scanId := interrupted(t, p, app.Pace{UnitTimeout: &short})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		hanging := twisted{Provider: fakeprovider.New(), regions: regions, hang: true}
		if _, err := p.scanner(hanging, sha256).Resume(ctx, scanId, app.Pace{}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the resume with no unit time-out gave %v, want its units to hang until the context ended", err)
		}
	})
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

// TestAScanWhoseEndWasLost covers "Scan resume" under "Operations" in the design: a
// resume of a scan whose units all ended, but whose end was never recorded, is refused
// while the scan may still be ending, and then has nothing to run: every unit that the
// scan planned has ended, so the scan is recorded as Ended, and gives up the locks that
// it still held, so that another scan can take them at once.
func TestAScanWhoseEndWasLost(t *testing.T) {
	t.Parallel()

	p := play(t)
	dying := p.scanner(fakeprovider.New(), sha256)
	dying.Store = endless{Store: p.store}
	report, err := dying.Start(t.Context(), app.Request{})
	if err == nil {
		t.Fatal("Start gave no error, want the one of EndScan")
	}
	if _, err = p.scanner(fakeprovider.New(), sha256).Resume(t.Context(), report.ScanId, app.Pace{}); !errors.Is(err, store.ErrScanRuns) {
		t.Errorf("Resume of the scan before its heartbeat is stale gave the error %v, want store.ErrScanRuns", err)
	}
	p.advance(store.StaleAfter + time.Minute)

	again, err := p.scanner(fakeprovider.New(), sha256).Resume(t.Context(), report.ScanId, app.Pace{})
	if err != nil || len(again.Results) != 0 {
		t.Errorf("Resume gave %d results and the error %v, want none and no error", len(again.Results), err)
	}
	if scan := p.row(report.ScanId); scan.State != store.ScanEnded {
		t.Errorf("the scan's state is %s after the resume, want Ended", scan.State)
	}
	if _, err = p.scanner(fakeprovider.New(), sha256).Start(t.Context(), app.Request{}); err != nil {
		t.Errorf("a later scan gave the error %v, want none", err)
	}
}

// TestAScanEndedMeanwhile covers "Scan resume" under "Operations" in the design: a
// resume with nothing left to run keeps the end of a scan that another process resumed
// and ended after this one read the scan's row.
func TestAScanEndedMeanwhile(t *testing.T) {
	t.Parallel()

	p := play(t)
	dying := p.scanner(fakeprovider.New(), sha256)
	dying.Store = endless{Store: p.store}
	report, err := dying.Start(t.Context(), app.Request{})
	if err == nil {
		t.Fatal("Start gave no error, want the one of EndScan")
	}
	p.advance(store.StaleAfter + time.Minute)
	var ended time.Time
	other := func() {
		if _, resumed := p.store.ResumeScan(t.Context(), report.ScanId, p.tick()); resumed != nil {
			t.Errorf("the other process's ResumeScan gave the error %v", resumed)
		}
		ended = p.tick()
		if ending := p.store.EndScan(t.Context(), report.ScanId, store.ScanEnded, ended); ending != nil {
			t.Errorf("the other process's EndScan gave the error %v", ending)
		}
	}

	if _, err = p.scanner(twisted{Provider: fakeprovider.New(), opening: other}, sha256).Resume(t.Context(), report.ScanId, app.Pace{}); err != nil {
		t.Errorf("Resume gave the error %v", err)
	}
	if scan := p.row(report.ScanId); scan.State != store.ScanEnded || !scan.Ended.Equal(ended) {
		t.Errorf("the scan's row is\n%+v\nwant Ended at %s, as the other process ended it", scan, ended)
	}
}

// TestAResumeRunsWhatTheScanPlanned covers "Scan resume" under "Operations" in the
// design: a resume runs the units that the scan planned, from the places that it found
// when it began. A Region that the provider lists only now is not scanned, and a Region
// that it no longer lists is still tried.
func TestAResumeRunsWhatTheScanPlanned(t *testing.T) {
	t.Parallel()

	one := []plugin.Region{{RegionId: fakeprovider.RegionId}}
	two := []plugin.Region{{RegionId: fakeprovider.RegionId}, {RegionId: "fake-region-2"}}
	for name, test := range map[string]struct {
		began, now []plugin.Region
	}{
		"ARegionListedOnlyNow":  {began: one, now: two},
		"ARegionNoLongerListed": {began: two, now: one},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			stopping := twisted{Provider: fakeprovider.New(), regions: test.began, failing: plugin.ErrCredentialsExpired}
			report, err := p.scanner(stopping, sha256).Start(t.Context(), app.Request{})
			if !errors.Is(err, plugin.ErrCredentialsExpired) {
				t.Fatalf("Start gave the error %v, want one that wraps plugin.ErrCredentialsExpired", err)
			}

			now := twisted{Provider: fakeprovider.New(), regions: test.now}
			again, err := p.scanner(now, sha256).Resume(t.Context(), report.ScanId, app.Pace{})
			if err != nil {
				t.Fatalf("Resume gave the error %v", err)
			}
			var regions []string
			for _, result := range again.Results {
				regions = append(regions, result.Unit.RegionId)
			}
			slices.Sort(regions)
			want := make([]string, 0, len(test.began))
			for _, region := range test.began {
				want = append(want, region.RegionId)
			}
			if !slices.Equal(regions, want) {
				t.Errorf("the resume ran the units of the Regions %v, want %v", regions, want)
			}
		})
	}
}

// cancelling is a store whose ResumeScan ends the context of the resume, so that the
// run that follows runs no unit.
type cancelling struct {
	store.Store

	cancel context.CancelFunc
}

func (c cancelling) ResumeScan(ctx context.Context, scanId int64, now time.Time) (store.Scan, error) {
	defer c.cancel()
	return c.Store.ResumeScan(ctx, scanId, now)
}

// TestTwoResumesAtOnce covers "Scan resume" under "Operations" in the design: of two
// processes that resume a scan at once, the one that the store refuses runs nothing.
func TestTwoResumesAtOnce(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanId := p.interrupted()
	first := func() {
		if _, err := p.store.ResumeScan(t.Context(), scanId, p.tick()); err != nil {
			t.Errorf("the other process's ResumeScan gave the error %v", err)
		}
	}
	report, err := p.scanner(twisted{Provider: fakeprovider.New(), opening: first}, sha256).Resume(t.Context(), scanId, app.Pace{})
	if !errors.Is(err, store.ErrScanRuns) || len(report.Results) != 0 {
		t.Errorf("Resume ran %+v and gave the error %v, want nothing run and store.ErrScanRuns", report.Results, err)
	}
	// The refusal says what to run once the other process has ended.
	if again := fmt.Sprintf("`disco scan resume %d`", scanId); err != nil && !strings.Contains(err.Error(), again) {
		t.Errorf("Resume gave the error %q, which does not print %s", err, again)
	}
}

// TestAResumeAfterAnotherEnded covers "Scan resume" under "Operations" in the design:
// a resume that runs no unit gives the scan's row back the state and the end that it
// had just before, also when another process resumed and ended the scan meanwhile.
func TestAResumeAfterAnotherEnded(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanId := p.interrupted()
	if _, err := p.scanner(fakeprovider.New(), sha256).Start(t.Context(), app.Request{}); err != nil {
		t.Fatalf("Start of the later scan gave the error %v", err)
	}
	var ended time.Time
	other := func() {
		if _, err := p.store.ResumeScan(t.Context(), scanId, p.tick()); err != nil {
			t.Errorf("the other process's ResumeScan gave the error %v", err)
		}
		ended = p.tick()
		if err := p.store.EndScan(t.Context(), scanId, store.ScanEnded, ended); err != nil {
			t.Errorf("the other process's EndScan gave the error %v", err)
		}
	}

	_, err := p.scanner(twisted{Provider: fakeprovider.New(), opening: other}, sha256).Resume(t.Context(), scanId, app.Pace{})
	if !errors.Is(err, store.ErrSuperseded) {
		t.Errorf("Resume gave the error %v, want store.ErrSuperseded", err)
	}
	if scan := p.row(scanId); scan.State != store.ScanEnded || !scan.Ended.Equal(ended) {
		t.Errorf("the scan's row is\n%+v\nwant Ended at %s, as the other process ended it", scan, ended)
	}
}

// TestAResumeThatRunsNothingGivesUpItsLocks covers "Scan locks" and "Scan resume"
// under "Operations" in the design: the resume of a scan whose process died holding
// a lock renews that lock, and gives it up when its run runs no unit, so that another
// scan can take it at once.
func TestAResumeThatRunsNothingGivesUpItsLocks(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanId := p.died()
	subAccount := []store.SubAccount{{ServiceProviderName: "Fake", SubAccountId: fakeprovider.SubAccountId}}
	if err := p.store.Lock(t.Context(), scanId, subAccount, p.tick()); err != nil {
		t.Fatalf("Lock gave the error %v", err)
	}
	p.advance(store.StaleAfter + time.Minute)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	resuming := p.scanner(fakeprovider.New(), sha256)
	resuming.Store = cancelling{Store: p.store, cancel: cancel}
	report, err := resuming.Resume(ctx, scanId, app.Pace{})
	ran := slices.ContainsFunc(report.Results, func(result engine.Result) bool { return result.Attempts > 0 })
	if !errors.Is(err, context.Canceled) || len(report.Results) == 0 || ran {
		t.Fatalf("Resume ran %+v and gave the error %v, want no unit run and context.Canceled", report.Results, err)
	}

	later, err := p.store.BeginScan(t.Context(), store.NewScan{
		ServiceProviderName: "Fake", PrincipalId: "fake:principal/tester", PluginVersion: version, PluginSHA256: sha256,
		Options: "{}", Started: p.tick(),
	})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	if err = p.store.Lock(t.Context(), later, subAccount, p.tick()); err != nil {
		t.Errorf("a later scan's Lock gave the error %v, want the lock", err)
	}
}

// TestAResumeThatIsRefused covers "Scan resume" under "Operations" in the design: a
// resume is refused when the plugin's build or the principal has changed since, and
// also for another provider, a scan that the store does not hold, one that runs, and
// options that cannot be read. A refused resume changes nothing of the scan's row.
func TestAResumeThatIsRefused(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		provider     plugin.Provider
		pluginSHA256 string
		want         error
	}{
		"AnotherBuildOfThePlugin": {
			provider: fakeprovider.New(), pluginSHA256: "0" + sha256[1:], want: app.ErrChanged,
		},
		"AnotherPrincipal": {provider: twisted{Provider: fakeprovider.New(), principal: "fake:principal/other"}, want: app.ErrChanged},
		"NoPrincipal":      {provider: twisted{Provider: fakeprovider.New(), anonymous: true}, want: app.ErrChanged},
		"AnotherProvider":  {provider: twisted{Provider: fakeprovider.New(), name: "Other"}, want: app.ErrChanged},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			scanId := p.interrupted()
			before := p.row(scanId)
			pluginSHA256 := test.pluginSHA256
			if pluginSHA256 == "" {
				pluginSHA256 = sha256
			}

			if _, err := p.scanner(test.provider, pluginSHA256).Resume(t.Context(), scanId, app.Pace{}); !errors.Is(err, test.want) {
				t.Errorf("Resume gave the error %v, want %v", err, test.want)
			}
			if after := p.row(scanId); after != before {
				t.Errorf("the scan's row is\n%+v\nafter the refusal, and was\n%+v", after, before)
			}
		})
	}

	t.Run("AScanTheStoreDoesNotHold", func(t *testing.T) {
		t.Parallel()

		p := play(t)
		if _, err := p.scanner(fakeprovider.New(), sha256).Resume(t.Context(), 7, app.Pace{}); !errors.Is(err, store.ErrNoScan) {
			t.Errorf("Resume gave the error %v, want store.ErrNoScan", err)
		}
	})
	t.Run("AScanThatRuns", func(t *testing.T) {
		t.Parallel()

		p := play(t)
		scanId, err := p.store.BeginScan(t.Context(), store.NewScan{
			ServiceProviderName: "Fake", PrincipalId: "fake:principal/tester", PluginVersion: version, PluginSHA256: sha256, Options: planned, Started: p.tick(),
		})
		if err != nil {
			t.Fatalf("BeginScan gave the error %v", err)
		}
		if _, err = p.scanner(fakeprovider.New(), sha256).Resume(t.Context(), scanId, app.Pace{}); !errors.Is(err, store.ErrScanRuns) {
			t.Errorf("Resume gave the error %v, want store.ErrScanRuns", err)
		}
	})
	for name, test := range map[string]struct {
		options string
		json    bool
	}{
		"OptionsThatCannotBeRead": {options: "not JSON", json: false},
		"OptionsWithNoPlaces":     {options: `{"Request": {"Only": {}}}`, json: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			scanId, err := p.store.BeginScan(t.Context(), store.NewScan{
				ServiceProviderName: "Fake", PrincipalId: "fake:principal/tester", PluginVersion: version, PluginSHA256: sha256, Options: test.options, Started: p.tick(),
			})
			if err != nil {
				t.Fatalf("BeginScan gave the error %v", err)
			}
			if err = p.store.EndScan(t.Context(), scanId, store.ScanInterrupted, p.tick()); err != nil {
				t.Fatalf("EndScan gave the error %v", err)
			}
			var unread *app.OptionsError
			if _, err = p.scanner(fakeprovider.New(), sha256).Resume(t.Context(), scanId, app.Pace{}); !errors.As(err, &unread) ||
				unread.ScanId != scanId || unread.Cause == nil {
				t.Errorf("Resume gave the error %v, want an *app.OptionsError of scan %d with its cause", err, scanId)
			}
			// The cause is the decoder's for text that is not JSON.
			var syntax *jsontext.SyntacticError
			if decoder := unread != nil && errors.As(unread.Cause, &syntax); unread != nil && decoder == test.json {
				t.Errorf("the cause %v is a syntax error of the decoder: %t, want %t", unread.Cause, decoder, !test.json)
			}
			if scan := p.row(scanId); scan.State != store.ScanInterrupted {
				t.Errorf("the scan's state is %s after the refusal, want Interrupted", scan.State)
			}
		})
	}
}

// TestAScannerWithNoPluginSHA256 covers "Scan resume" under "Operations" in the
// design: a Scanner that cannot tell one build of the plugin from another starts no
// scan and resumes none, and changes nothing.
func TestAScannerWithNoPluginSHA256(t *testing.T) {
	t.Parallel()

	p := play(t)
	scanId := p.interrupted()
	before := p.row(scanId)
	blind := p.scanner(fakeprovider.New(), "")
	if _, err := blind.Start(t.Context(), app.Request{}); !errors.Is(err, app.ErrNoPluginSHA256) {
		t.Errorf("Start gave the error %v, want app.ErrNoPluginSHA256", err)
	}
	if _, err := blind.Resume(t.Context(), scanId, app.Pace{}); !errors.Is(err, app.ErrNoPluginSHA256) {
		t.Errorf("Resume gave the error %v, want app.ErrNoPluginSHA256", err)
	}
	if after := p.row(scanId); after != before {
		t.Errorf("the scan's row is\n%+v\nafter the refusals, and was\n%+v", after, before)
	}
	if _, found, err := p.store.ReadScan(t.Context(), scanId+1); err != nil || found {
		t.Errorf("ReadScan of the scan after gave %v and the error %v, want no scan", found, err)
	}
}

// TestARequestThatCannotBeScanned covers "Scan resume" under "Operations" in the
// design: a request that names a Sub Account the provider does not have is refused
// before the scan is recorded, so no scan row is left to resume.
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
// Interrupted, so that it can be resumed later.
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
