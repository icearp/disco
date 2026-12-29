package app_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/internal/store/sqlite"
	"github.com/icearp/disco/plugin"
)

// listing is the fake provider with a list of resource types.
type listing struct {
	plugin.Provider

	types   []string
	foundIn map[string]string
}

func (l listing) Descriptor() plugin.Descriptor {
	descriptor := l.Provider.Descriptor()
	descriptor.Coverage = &plugin.Coverage{List: "a list", Types: l.types, FoundIn: l.foundIn}
	return descriptor
}

// A type that the list names twice counts once, and one that the plugin collects and the list
// lacks is counted apart, so that it does not raise the ratio.
func TestCoverageCountsEachTypeOnce(t *testing.T) {
	t.Parallel()

	covered, err := (&app.Plugin{Provider: listing{fakeprovider.New(), []string{"Fake::Thing", "Fake::Thing", "Fake::Other"}, nil}}).Coverage()
	if err != nil {
		t.Fatal(err)
	}
	if want := []app.ServiceCoverage{{Service: "Fake", Types: 2, Collected: 1, NotCollected: 1}}; !slices.Equal(covered.Services(), want) || covered.Unlisted != 0 {
		t.Errorf("counted %+v with %d not in the list, want %+v and none", covered.Services(), covered.Unlisted, want)
	}
	covered, err = (&app.Plugin{Provider: listing{fakeprovider.New(), []string{"Fake::Other"}, nil}}).Coverage()
	if err != nil || covered.Unlisted != 1 || covered.Services()[0].Collected != 0 {
		t.Errorf("counted %+v and the error %v, want one type that is not in the list", covered, err)
	}
	if _, err = (&app.Plugin{Provider: listing{fakeprovider.New(), nil, nil}}).Coverage(); !errors.Is(err, app.ErrNoCoverage) {
		t.Errorf("a list with no type gave the error %v, want ErrNoCoverage", err)
	}
}

// A type that is said to be found in one that the plugin does not collect is not covered.
func TestCoverageOfATypeThatIsFoundNowhere(t *testing.T) {
	t.Parallel()

	covered, err := (&app.Plugin{Provider: listing{
		fakeprovider.New(),
		[]string{"Fake::Part", "Fake::Thing", "Fake::Wrong", "Fake::Zone"},
		map[string]string{"Fake::Part": "Fake::Thing", "Fake::Wrong": "Fake::Part", "Fake::Zone": "Fake::Thing"},
	}}).Coverage()
	if err != nil {
		t.Fatal(err)
	}
	if want := []app.ServiceCoverage{{Service: "Fake", Types: 4, Collected: 1, InAnother: 2, NotCollected: 1}}; !slices.Equal(covered.Services(), want) {
		t.Errorf("counted %+v, want %+v", covered.Services(), want)
	}
	if wrong := covered.Types[2]; wrong.FoundIn != nil || wrong.Reason == nil {
		t.Errorf("the row is %+v, want a reason and no other type", wrong)
	}
}

// The latest scan of another provider is no scan of this one.
func TestLastScanIsOfTheProvider(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "disco.db")
	written, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for index, provider := range []string{"Fake", "Fake", "Other"} {
		if _, err = written.BeginScan(t.Context(), store.NewScan{ServiceProviderName: provider, Started: time.Date(2026, time.December, 2, index, 0, 0, 0, time.UTC)}); err != nil {
			t.Fatal(err)
		}
	}
	if err = written.Close(); err != nil {
		t.Fatal(err)
	}
	database, err := app.OpenToRead(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close() //nolint:errcheck // it was only read
	if last, _, err := database.LastScan(t.Context(), "Fake"); err != nil || last.ScanId != 2 {
		t.Errorf("LastScan gave scan %d and the error %v, want scan 2", last.ScanId, err)
	}
	if last, _, err := database.LastScan(t.Context(), "None"); !errors.Is(err, app.ErrNoScan) {
		t.Errorf("LastScan gave scan %d and the error %v, want ErrNoScan", last.ScanId, err)
	}
}

// ofNobody is the fake provider with no Sub Account.
type ofNobody struct{ plugin.Provider }

func (o ofNobody) Open(ctx context.Context, options map[string]string) (plugin.Session, error) {
	session, err := o.Provider.Open(ctx, options)
	return noSubAccount{session}, err
}

type noSubAccount struct{ plugin.Session }

func (noSubAccount) SubAccounts(context.Context, plugin.Partition) ([]plugin.SubAccount, error) {
	return nil, nil
}

// Where nothing was asked, nothing may read as no missing permission.
func TestCheckPermissionsOfNoSubAccount(t *testing.T) {
	t.Parallel()

	if got, err := (&app.Plugin{Provider: ofNobody{fakeprovider.New()}}).CheckPermissions(t.Context(), nil); !errors.Is(err, app.ErrNothingToCheck) {
		t.Errorf("CheckPermissions gave %+v and the error %v, want ErrNothingToCheck", got, err)
	}
}

// interrupted is the fake provider with a session in which the first question ends the
// context, as an interrupt does.
type interrupted struct {
	plugin.Provider

	asked  *int
	cancel context.CancelFunc
}

func (i interrupted) Open(ctx context.Context, options map[string]string) (plugin.Session, error) {
	session, err := i.Provider.Open(ctx, options)
	return interruptedSession{session, i}, err
}

type interruptedSession struct {
	plugin.Session

	of interrupted
}

func (s interruptedSession) CheckPermissions(context.Context, plugin.SubAccount) (plugin.PermissionCheck, error) {
	*s.of.asked++
	s.of.cancel()
	return plugin.PermissionCheck{}, nil
}

// After an interrupt no other Sub Account is asked about, and the check reads as unfinished.
func TestCheckPermissionsStopsAtAnInterrupt(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	asked := 0
	provider := interrupted{fakeprovider.New(), &asked, cancel}
	_, err := (&app.Plugin{Provider: provider}).CheckPermissions(ctx, map[string]string{fakeprovider.SubAccountsOption: "3"})
	if asked != 1 || !errors.Is(err, context.Canceled) {
		t.Errorf("asked about %d Sub Accounts and gave the error %v, want 1 and context.Canceled", asked, err)
	}
}

// docs/architecture.md, "Threat model and release integrity", at Provenance: the line runs as it is in a shell.
func TestBuildCheck(t *testing.T) {
	t.Parallel()

	one := app.Installed{Key: "fake", Executable: "/the data/disco-fake", Source: "icearp/disco-fake"}
	if got, want := one.BuildCheck(), "gh attestation verify '/the data/disco-fake' --repo icearp/disco-fake"; got != want {
		t.Errorf("BuildCheck gave %q, want %q", got, want)
	}
	one.Source = ""
	if got := one.BuildCheck(); got != "" {
		t.Errorf("BuildCheck gave %q for a plugin of unknown source, want nothing", got)
	}
}
