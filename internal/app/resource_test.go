package app_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"path/filepath"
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

// into plays the try into a database. It finds everything that there is.
func (s sighting) into(t *testing.T, database store.Store, at time.Time) {
	t.Helper()

	const subAccount = "111122223333"
	if err := database.Lock(t.Context(), s.scanId, []store.SubAccount{{ServiceProviderName: s.provider, SubAccountId: subAccount}}, at); err != nil {
		t.Fatalf("Lock gave the error %v", err)
	}
	staging, err := database.BeginUnit(t.Context(), store.Unit{
		ScanId: s.scanId, ServiceProviderName: s.provider, CollectorId: "fake.thing", SubAccountId: subAccount,
		ResourceTypes: []string{"T"}, Replacement: map[string]string{"T": "UniqueId"}, Started: at,
	})
	if err != nil {
		t.Fatalf("BeginUnit gave the error %v", err)
	}
	for _, ids := range s.found {
		record := store.Record{}
		record.ResourceId, record.UniqueId, record.ResourceType, record.SubAccountId = ids[0], ids[1], "T", subAccount
		record.Properties = jsontext.Value(`{}`)
		if err := staging.Stage(t.Context(), record); err != nil {
			t.Fatalf("Stage gave the error %v", err)
		}
	}
	if err := staging.Complete(t.Context(), store.End{Outcome: store.Complete, Ended: at.Add(time.Second)}, change.Apply); err != nil {
		t.Fatalf("Complete gave the error %v", err)
	}
}

// docs/architecture.md, "CLI surface", at One resource: which resource an ID is that
// several have or had, and what is said of one that is gone.
func TestTheResourceThatAnIdNames(t *testing.T) {
	t.Parallel()

	database := inventoryOf(
		t,
		sighting{1, "Fake", [][2]string{{"a", "u-1"}, {"other", "a"}}},
		sighting{1, "Other", [][2]string{{"b", "o-1"}}},
		sighting{2, "Fake", [][2]string{{"b", "u-1"}, {"other", "a"}, {"brief", "u-2"}, {"namesake", "b"}}},
		sighting{2, "Fake", [][2]string{{"b", "u-1"}, {"other", "a"}, {"namesake", "b"}}},
		sighting{3, "Fake", [][2]string{{"other", "a"}}},
	)
	for _, one := range []struct {
		id     string
		scanId int64
		want   string
		gone   app.GoneError
		err    error
	}{
		{id: "a", scanId: 1, want: "a"},
		{id: "a", scanId: app.Latest, gone: app.GoneError{ResourceId: "a", DeletedScanId: 2, LastScanId: 1, NextResourceId: "b"}},
		{id: "a", scanId: 2, err: app.ErrNotThen},
		{id: "u-1", scanId: 1, want: "a"},
		{id: "u-1", scanId: 2, want: "b"},
		{id: "u-1", scanId: app.Latest, gone: app.GoneError{ResourceId: "b", DeletedScanId: 3, LastScanId: 2}},
		{id: "b", scanId: 2, err: app.ErrSharedId},
		{id: "brief", scanId: app.Latest, gone: app.GoneError{ResourceId: "brief", DeletedScanId: 2}},
		{id: "brief", scanId: 2, err: app.ErrNotThen},
		{id: "nobody", scanId: app.Latest, err: app.ErrNoResource},
	} {
		row, err := database.Resource(t.Context(), one.id, one.scanId)
		var gone *app.GoneError
		if !errors.As(err, &gone) {
			gone = &app.GoneError{}
			if !errors.Is(err, one.err) {
				t.Errorf("%s as of scan %d gave the error %v, want %v", one.id, one.scanId, err, one.err)
			}
		}
		if got := strings.Trim(string(row.Value("ResourceId")), `"`); *gone != one.gone || (one.want != "" && got != one.want) {
			t.Errorf("%s as of scan %d is %s, with %+v; want %s and %+v", one.id, one.scanId, got, *gone, one.want, one.gone)
		}
	}

	_, err := database.Resource(t.Context(), "b", 2)
	for _, provider := range []string{"Fake", "Other"} {
		if err == nil || !strings.Contains(err.Error(), "\n  b  of "+provider) {
			t.Errorf("the ResourceId of two providers gave the error %v, want one that names %s", err, provider)
		}
	}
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
}

// The same section: a ResourceId that was used again is that of the resource that had it
// last, also where that one was renamed. The last state is that of the scan before the one
// that found it gone, also where that one had seen it first.
func TestAResourceIdUsedAgainThatIsGone(t *testing.T) {
	t.Parallel()

	database := inventoryOf(
		t,
		sighting{1, "Fake", [][2]string{{"a", "u-1"}, {"dropped", "u-3"}}},
		sighting{2, "Fake", [][2]string{{"dropped", "u-3"}}},
		sighting{2, "Fake", nil},
		sighting{3, "Fake", [][2]string{{"a", "u-2"}}},
		sighting{4, "Fake", [][2]string{{"c", "u-2"}}},
	)
	for id, want := range map[string]app.GoneError{
		"a":       {ResourceId: "a", DeletedScanId: 4, LastScanId: 3, NextResourceId: "c"},
		"dropped": {ResourceId: "dropped", DeletedScanId: 2, LastScanId: 1},
	} {
		_, err := database.Resource(t.Context(), id, app.Latest)
		var gone *app.GoneError
		if !errors.As(err, &gone) || *gone != want {
			t.Errorf("%s gave the error %+v, want %+v", id, err, want)
		}
	}
}

// The same section: a resource that has its ResourceId since a rename is named by the one
// that it had at the scan, also after several renames there and back.
func TestTheEarlierIdOfARenamedResource(t *testing.T) {
	t.Parallel()

	var renames []sighting
	for at, id := range []string{"a", "b", "a", "c", "a", "d"} {
		renames = append(renames, sighting{int64(at + 2), "Fake", [][2]string{{id, "u-1"}}})
	}
	database := inventoryOf(t, append([]sighting{{1, "Fake", nil}}, renames...)...)
	for scanId, want := range map[int64]string{1: "", 2: "a", 3: "b", 4: "a", 5: "c", 6: "a"} {
		_, err := database.Resource(t.Context(), "d", scanId)
		var notThen *app.NotThenError
		if !errors.As(err, &notThen) || !errors.Is(err, app.ErrNotThen) || notThen.ThenResourceId != want {
			t.Errorf("d as of scan %d gave the error %v, want the earlier ResourceId %q", scanId, err, want)
		}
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

// A resource that a scan takes out while it is read is no resource without relationships.
func TestAResourceThatGoesWhileItIsRead(t *testing.T) {
	t.Parallel()

	for name, read := range map[string]func(*app.Database) error{
		"Resource": func(d *app.Database) error { _, err := d.Resource(t.Context(), "a", app.Latest); return err },
		"Related": func(d *app.Database) error {
			_, err := d.Related(t.Context(), "a", app.RelatedFilter{Out: true, In: true})
			return err
		},
	} {
		written, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "disco.db"))
		if err != nil {
			t.Fatalf("Open gave the error %v", err)
		}
		at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
		scanId, err := written.BeginScan(t.Context(), store.NewScan{Started: at})
		if err != nil {
			t.Fatalf("BeginScan gave the error %v", err)
		}
		sighting{scanId, "Fake", [][2]string{{"a", "u-1"}}}.into(t, written, at)
		var once sync.Once
		database := app.NewDatabase(changing{written, func() {
			once.Do(func() { sighting{scanId, "Fake", nil}.into(t, written, at.Add(time.Minute)) })
		}})
		var gone *app.GoneError
		if err := read(database); !errors.As(err, &gone) {
			t.Errorf("%s gave the error %v, want a GoneError", name, err)
		}
		if err := written.Close(); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	}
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
