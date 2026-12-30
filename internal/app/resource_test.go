package app_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
)

// sighting is one try of a unit: its scan, its service provider and what it finds, each
// resource as its ResourceId and its unique ID.
type sighting struct {
	scanId   int64
	provider string
	found    [][2]string
	region   string
	failed   bool
}

func seen(scanId int64, provider string, found [][2]string) sighting {
	return sighting{scanId: scanId, provider: provider, found: found}
}

// in returns the try in a Region.
func (s sighting) in(region string) sighting {
	s.region = region
	return s
}

// cutShort returns the try as one that failed after it had sent what it found.
func (s sighting) cutShort() sighting {
	s.failed = true
	return s
}

// inventoryOf returns a database that some units were played into.
func inventoryOf(t *testing.T, units ...sighting) *app.Database {
	t.Helper()

	path := filepath.Join(t.TempDir(), "disco.db")
	written, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	var scanId int64
	for _, unit := range units {
		at = at.Add(time.Minute)
		for ; scanId < unit.scanId; at = at.Add(time.Minute) {
			if err = written.Unlock(t.Context(), scanId); err != nil {
				t.Fatalf("Unlock gave the error %v", err)
			}
			if scanId, err = written.BeginScan(t.Context(), store.NewScan{Started: at}); err != nil {
				t.Fatalf("BeginScan gave the error %v", err)
			}
		}
		unit.into(t, written, at)
	}
	if err = written.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	database, err := app.OpenToRead(t.Context(), path)
	if err != nil {
		t.Fatalf("OpenToRead gave the error %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	})
	return database
}

// into plays the try into a database. One that is not cut short finds everything there is.
func (s sighting) into(t *testing.T, database store.Store, at time.Time) {
	t.Helper()

	const subAccount = "111122223333"
	if err := database.Lock(t.Context(), s.scanId, []store.SubAccount{{ServiceProviderName: s.provider, SubAccountId: subAccount}}, at); err != nil {
		t.Fatalf("Lock gave the error %v", err)
	}
	staging, err := database.BeginUnit(t.Context(), store.Unit{
		ScanId: s.scanId, ServiceProviderName: s.provider, CollectorId: "fake.thing", SubAccountId: subAccount, RegionId: s.region,
		ResourceTypes: []string{"T"}, Replacement: map[string]string{"T": "UniqueId"}, Started: at,
	})
	if err != nil {
		t.Fatalf("BeginUnit gave the error %v", err)
	}
	for _, ids := range s.found {
		record := store.Record{}
		record.ResourceId, record.UniqueId, record.ResourceType, record.SubAccountId, record.RegionId = ids[0], ids[1], "T", subAccount, s.region
		record.Properties = jsontext.Value(`{}`)
		if err := staging.Stage(t.Context(), record); err != nil {
			t.Fatalf("Stage gave the error %v", err)
		}
	}
	outcome := store.Complete
	if s.failed {
		outcome = store.Failed
	}
	if err := staging.Complete(t.Context(), store.End{Outcome: outcome, Ended: at.Add(time.Second)}, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
}

// answer is what a lookup of an ID gave: a ResourceId, or one of the errors.
type answer struct {
	resourceId string
	gone       app.GoneError
	then       []string // of a NotThenError
	known      []string // of a NotThenError
	shared     map[string][]string
}

func answerOf(t *testing.T, database *app.Database, id string, scanId int64) answer {
	t.Helper()

	row, err := database.Resource(t.Context(), id, scanId)
	var gone *app.GoneError
	var notThen *app.NotThenError
	var shared *app.SharedIdError
	switch {
	case err == nil:
		return answer{resourceId: strings.Trim(string(row.Value("ResourceId")), `"`)}
	case errors.As(err, &gone) && gone.Id == id:
		got := *gone
		got.Id = ""
		return answer{gone: got}
	case errors.As(err, &notThen) && notThen.Id == id && notThen.ScanId == scanId:
		return answer{then: notThen.Then, known: notThen.Known}
	case errors.As(err, &shared) && shared.Id == id:
		return answer{shared: shared.ByProvider}
	}
	t.Errorf("%s as of scan %d gave the error %v", id, scanId, err)
	return answer{}
}

// docs/architecture.md, "CLI surface", at One resource: which resource an ID is that
// several have or had, and what is said of one that is gone or has another ResourceId.
func TestTheResourceThatAnIdNames(t *testing.T) {
	t.Parallel()

	type found = [][2]string
	type asked struct {
		id     string
		scanId int64
	}
	for name, test := range map[string]struct {
		units []sighting
		want  map[asked]answer
	}{
		"several with one ID": {
			[]sighting{
				seen(1, "Fake", found{{"a", "u-1"}, {"other", "a"}}),
				seen(1, "Other", found{{"b", "o-1"}}),
				seen(2, "Fake", found{{"b", "u-1"}, {"other", "a"}, {"brief", "u-2"}, {"namesake", "b"}}),
				seen(2, "Fake", found{{"b", "u-1"}, {"other", "a"}, {"namesake", "b"}}),
				seen(3, "Fake", found{{"other", "a"}}),
			},
			map[asked]answer{
				{"a", 1}:              {resourceId: "a"},
				{"a", 2}:              {then: []string{"b"}, known: []string{"a"}},
				{"a", app.Latest}:     {gone: app.GoneError{ResourceId: "b", DeletedScanId: 3, LastScanId: 2, LastResourceId: "b"}},
				{"u-1", 1}:            {resourceId: "a"},
				{"u-1", 2}:            {resourceId: "b"},
				{"u-1", app.Latest}:   {gone: app.GoneError{ResourceId: "b", DeletedScanId: 3, LastScanId: 2, LastResourceId: "b"}},
				{"b", 2}:              {shared: map[string][]string{"Fake": {"b"}, "Other": {"b"}}},
				{"brief", 2}:          {known: []string{"brief"}},
				{"brief", app.Latest}: {gone: app.GoneError{ResourceId: "brief", DeletedScanId: 2}},
			},
		},
		"an ID used again and renamed": {
			[]sighting{
				seen(1, "Fake", found{{"a", "u-1"}, {"dropped", "u-3"}}),
				seen(2, "Fake", found{{"dropped", "u-3"}}),
				seen(2, "Fake", nil),
				seen(3, "Fake", found{{"a", "u-2"}}),
				seen(4, "Fake", found{{"c", "u-2"}}),
			},
			map[asked]answer{
				{"a", 2}:                {known: []string{"a"}},
				{"a", app.Latest}:       {gone: app.GoneError{NextResourceId: "c", DeletedScanId: 4}},
				{"c", 3}:                {then: []string{"a"}, known: []string{"c"}},
				{"dropped", app.Latest}: {gone: app.GoneError{ResourceId: "dropped", DeletedScanId: 2, LastScanId: 1, LastResourceId: "dropped"}},
			},
		},
		"renamed twice, and the name between used again": {
			[]sighting{
				seen(1, "Fake", found{{"a", "u-1"}}),
				seen(2, "Fake", found{{"b", "u-1"}}),
				seen(3, "Fake", found{{"c", "u-1"}}),
				seen(4, "Fake", found{{"c", "u-1"}, {"b", "u-2"}}),
			},
			map[asked]answer{
				{"a", 2}:          {then: []string{"b"}, known: []string{"a"}},
				{"a", 4}:          {then: []string{"c"}, known: []string{"a"}},
				{"a", app.Latest}: {gone: app.GoneError{NextResourceId: "c", DeletedScanId: 2}},
				{"b", 1}:          {then: []string{"a"}, known: []string{"b"}},
				{"b", 3}:          {then: []string{"c"}, known: []string{"b"}},
			},
		},
		"replaced": {
			[]sighting{seen(1, "Fake", found{{"x", "u-1"}}), seen(2, "Fake", found{{"x", "u-2"}})},
			map[asked]answer{
				{"x", 1}:            {resourceId: "x"},
				{"u-1", 2}:          {known: []string{"x"}},
				{"u-1", app.Latest}: {gone: app.GoneError{ResourceId: "x", DeletedScanId: 2, LastScanId: 1, LastResourceId: "x", Replaced: true}},
				{"u-2", app.Latest}: {resourceId: "x"},
			},
		},
		"gone, and the ResourceId is that of another provider's resource": {
			[]sighting{seen(1, "Fake", found{{"x", "u-1"}}), seen(1, "Other", found{{"x", "o-1"}}), seen(2, "Fake", nil)},
			map[asked]answer{{"u-1", app.Latest}: {gone: app.GoneError{ResourceId: "x", DeletedScanId: 2, LastScanId: 1, LastResourceId: "x"}}},
		},
		"gone from two providers": {
			[]sighting{seen(1, "Fake", found{{"x", "u-1"}}), seen(1, "Other", found{{"x", "o-1"}}), seen(2, "Fake", nil), seen(2, "Other", nil)},
			map[asked]answer{{"x", app.Latest}: {shared: map[string][]string{"Fake": {"x"}, "Other": {"x"}}}},
		},
		"replaced and renamed in one scan": {
			[]sighting{seen(1, "Fake", found{{"a", "u-1"}}), seen(2, "Fake", found{{"a", "u-2"}}), seen(2, "Fake", found{{"c", "u-2"}})},
			map[asked]answer{{"c", 1}: {known: []string{"c"}}},
		},
		"found under the new ResourceId first, and then by a try that failed under the old one": {
			[]sighting{
				seen(1, "Fake", found{{"b", "u-1"}}).in("r-2"),
				seen(1, "Fake", found{{"a", "u-1"}}).in("r-1").cutShort(),
				seen(1, "Fake", nil).in("r-1"),
				seen(2, "Fake", found{{"b", "u-1"}}).in("r-2"),
			},
			map[asked]answer{
				{"a", 1}:          {then: []string{"b"}, known: []string{"a"}},
				{"a", app.Latest}: {gone: app.GoneError{NextResourceId: "b", DeletedScanId: 1}},
				{"b", app.Latest}: {resourceId: "b"},
			},
		},
		"the same, and gone": {
			[]sighting{
				seen(1, "Fake", found{{"b", "u-1"}}).in("r-2"),
				seen(1, "Fake", found{{"a", "u-1"}}).in("r-1").cutShort(),
				seen(1, "Fake", nil).in("r-1"),
				seen(2, "Fake", nil).in("r-2"),
			},
			map[asked]answer{
				{"a", app.Latest}:   {gone: app.GoneError{ResourceId: "b", DeletedScanId: 2, LastScanId: 1, LastResourceId: "b"}},
				{"b", app.Latest}:   {gone: app.GoneError{ResourceId: "b", DeletedScanId: 2, LastScanId: 1, LastResourceId: "b"}},
				{"u-1", app.Latest}: {gone: app.GoneError{ResourceId: "b", DeletedScanId: 2, LastScanId: 1, LastResourceId: "b"}},
			},
		},
		"renamed and gone in one scan": {
			[]sighting{seen(1, "Fake", found{{"a", "u-1"}}), seen(2, "Fake", found{{"b", "u-1"}}), seen(2, "Fake", nil)},
			map[asked]answer{
				{"a", app.Latest}: {gone: app.GoneError{ResourceId: "b", DeletedScanId: 2, LastScanId: 1, LastResourceId: "a"}},
				{"b", app.Latest}: {gone: app.GoneError{ResourceId: "b", DeletedScanId: 2, LastScanId: 1, LastResourceId: "a"}},
			},
		},
		"several with one unique ID": {
			[]sighting{
				seen(1, "Fake", found{{"z", "u-1"}}).in("r-1"),
				seen(1, "Fake", found{{"y", "u-1"}}).in("r-2"),
			},
			map[asked]answer{{"u-1", 1}: {shared: map[string][]string{"Fake": {"y", "z"}}}},
		},
		"renamed there and back": {
			[]sighting{
				seen(1, "Fake", nil),
				seen(2, "Fake", found{{"a", "u-1"}}),
				seen(3, "Fake", found{{"b", "u-1"}}),
				seen(4, "Fake", found{{"a", "u-1"}}),
				seen(5, "Fake", found{{"d", "u-1"}}),
			},
			map[asked]answer{
				{"d", 1}:          {known: []string{"d"}},
				{"d", 2}:          {then: []string{"a"}, known: []string{"d"}},
				{"d", 3}:          {then: []string{"b"}, known: []string{"d"}},
				{"d", 4}:          {then: []string{"a"}, known: []string{"d"}},
				{"a", 3}:          {then: []string{"b"}, known: []string{"a"}},
				{"a", app.Latest}: {gone: app.GoneError{NextResourceId: "d", DeletedScanId: 5}},
				{"b", app.Latest}: {gone: app.GoneError{NextResourceId: "d", DeletedScanId: 4}},
			},
		},
	} {
		database := inventoryOf(t, test.units...)
		for of, want := range test.want {
			if got := answerOf(t, database, of.id, of.scanId); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %s as of scan %d gave %+v, want %+v", name, of.id, of.scanId, got, want)
			}
		}
	}
}

// The same section: the history of a unique ID is that of its last ResourceId, without what
// another service provider has under it. An ID that nothing has or had is an error.
func TestTheHistoryOfAnId(t *testing.T) {
	t.Parallel()

	database := inventoryOf(
		t,
		seen(1, "Fake", [][2]string{{"a", "u-1"}}),
		seen(1, "Other", [][2]string{{"b", "o-1"}}),
		seen(2, "Fake", [][2]string{{"b", "u-1"}}),
		seen(3, "Fake", nil),
	)
	history, err := database.History(t.Context(), "u-1")
	if err != nil {
		t.Fatalf("History gave the error %v", err)
	}
	var got []string
	for _, row := range history.Rows {
		got = append(got, string(row.Value("ServiceProviderName"))+string(row.Value("ChangeType")))
	}
	if want := []string{`"Fake""Deleted"`, `"Fake""Renamed"`, `"Fake""Discovered"`}; !slices.Equal(got, want) {
		t.Errorf("the history is %v, want %v", got, want)
	}
	if _, err = database.Resource(t.Context(), "nobody", app.Latest); !errors.Is(err, app.ErrNoResource) {
		t.Errorf("an ID that nothing has gave the error %v, want ErrNoResource", err)
	}
	if _, err = database.History(t.Context(), "nobody"); !errors.Is(err, app.ErrNoResource) {
		t.Errorf("the history of an ID that nothing has gave the error %v, want ErrNoResource", err)
	}
}

// changing is a store in which a scan takes out the resources between two reads.
type changing struct {
	store.Store

	change func()
}

func (c changing) Known(ctx context.Context, id string) ([]store.Known, error) {
	found, err := c.Store.Known(ctx, id)
	c.change()
	return found, err
}

// A resource that a scan takes out while it is read is no resource without relationships,
// and neither is one that another resource takes the place of.
func TestAResourceThatGoesWhileItIsRead(t *testing.T) {
	t.Parallel()

	isGone := func(err error) bool {
		var gone *app.GoneError
		return errors.As(err, &gone)
	}
	isChanged := func(err error) bool { return errors.Is(err, app.ErrChanged) }
	for name, read := range map[string]func(*app.Database) error{
		"Resource": func(d *app.Database) error { _, err := d.Resource(t.Context(), "a", app.Latest); return err },
		"Related": func(d *app.Database) error {
			_, err := d.Related(t.Context(), "a", app.RelatedFilter{Out: true, In: true})
			return err
		},
	} {
		if err := whileChanging(t, nil, read); !isGone(err) {
			t.Errorf("%s of a resource that goes gave the error %v, want a GoneError", name, err)
		}
		if err := whileChanging(t, [][2]string{{"a", "u-2"}}, read); !isChanged(err) {
			t.Errorf("%s of a resource that is replaced gave the error %v, want ErrChanged", name, err)
		}
	}
}

// withoutRows is a store that took the rows out in the meantime, as it does with a resource
// that nothing uses.
type withoutRows struct{ store.Store }

func (withoutRows) Renames(context.Context, []int64) (map[int64][]store.Known, error) {
	return map[int64][]store.Known{}, nil
}

func TestAResourceWithoutRows(t *testing.T) {
	t.Parallel()

	err := whileChanging(t, nil, func(d *app.Database) error {
		if _, err := d.Resource(t.Context(), "a", app.Latest); err == nil {
			t.Error("the resource is not gone")
		}
		_, err := app.NewDatabase(withoutRows{app.StoreOf(d)}).Resource(t.Context(), "a", app.Latest)
		return err
	})
	if !errors.Is(err, app.ErrChanged) {
		t.Errorf("the read gave the error %v, want ErrChanged", err)
	}
}

// whileChanging returns the error of a read of a database that has the resource a, in which
// a scan finds other resources once the read has looked the ID up.
func whileChanging(t *testing.T, found [][2]string, read func(*app.Database) error) error {
	t.Helper()

	written, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "disco.db"))
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	defer func() {
		if closeErr := written.Close(); closeErr != nil {
			t.Errorf("Close gave the error %v", closeErr)
		}
	}()
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	scanId, err := written.BeginScan(t.Context(), store.NewScan{Started: at})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	seen(scanId, "Fake", [][2]string{{"a", "u-1"}}).into(t, written, at)
	var once sync.Once
	return read(app.NewDatabase(changing{written, func() {
		once.Do(func() { seen(scanId, "Fake", found).into(t, written, at.Add(time.Minute)) })
	}}))
}

// docs/architecture.md, "CLI surface", at One resource: --as-of takes the number of a scan,
// or a time, which stands for the last scan that had ended then.
func TestTheScanThatAsOfNames(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	written, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	// The first two scans end after an hour. The third dies as it begins, which counts as
	// its end, and the fourth runs.
	day := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	for number, began := range []time.Time{day, day.Add(2 * time.Hour), day.Add(4 * time.Hour), time.Now()} {
		var scanId int64
		if scanId, err = written.BeginScan(t.Context(), store.NewScan{Started: began}); err != nil {
			t.Fatalf("BeginScan gave the error %v", err)
		}
		if number >= 2 {
			continue
		}
		if err = written.EndScan(t.Context(), scanId, store.ScanEnded, began.Add(time.Hour)); err != nil {
			t.Fatalf("EndScan gave the error %v", err)
		}
	}
	if err = written.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	database, err := app.OpenToRead(t.Context(), path)
	if err != nil {
		t.Fatalf("OpenToRead gave the error %v", err)
	}
	defer func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	}()

	for text, want := range map[string]struct {
		scanId int64
		err    error
	}{
		"1":                         {1, nil},
		"3":                         {3, nil},
		"4":                         {4, nil},
		"5":                         {0, app.ErrNoScan},
		"0":                         {0, app.ErrSince},
		"yesterday":                 {0, app.ErrSince},
		"2026-12-24":                {0, app.ErrNoScan},
		"2026-12-24T00:59:59Z":      {0, app.ErrNoScan},
		"2026-12-24T01:00:00Z":      {1, nil},
		"2026-12-24T02:59:59Z":      {1, nil},
		"2026-12-24T04:00:00+01:00": {2, nil},
		"2026-12-24T03:59:59Z":      {2, nil},
		"2026-12-25":                {3, nil},
		"2999-01-01":                {3, nil},
	} {
		scan, err := database.AsOf(t.Context(), text)
		if scan.ScanId != want.scanId || !errors.Is(err, want.err) {
			t.Errorf("AsOf(%q) gave scan %d and the error %v, want %d and %v", text, scan.ScanId, err, want.scanId, want.err)
		}
	}
}
