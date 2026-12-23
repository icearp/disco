package changetest

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
)

// scenarios holds one file for each golden scenario.
//
//go:embed testdata/*.json
var scenarios embed.FS

// Ledger is an inventory that a scenario is played into.
type Ledger interface {
	// BeginScan starts the next scan.
	BeginScan(ctx context.Context) error

	// Unit takes what one unit of the scan sent, ends the unit with its outcome and
	// runs the change rules for it.
	Unit(ctx context.Context, unit Unit, records []change.Version) error

	// Changes returns what the scan has logged so far.
	Changes(ctx context.Context) ([]change.Change, error)
}

// Unit is one scan unit of a scenario.
type Unit struct {
	CollectorId  string `json:"CollectorId"`
	SubAccountId string `json:"SubAccountId"`
	RegionId     string `json:"RegionId,omitzero"`

	// ResourceTypes are the types the collector vouches for.
	ResourceTypes []string `json:"ResourceTypes"`

	// Outcome is the unit's outcome, as in "Complete" or "Partial".
	Outcome string `json:"Outcome"`

	// Schema is the collector's schema in this scan.
	Schema change.Schema `json:"-"`

	// Replacement is the collector's statement for each resource type.
	Replacement map[string]string `json:"Replacement,omitzero"`
}

// scenario is the content of one golden file.
type scenario struct {
	// About says which rule of the design the scenario covers.
	About string `json:"About"`

	// Schemas holds the collector schemas the units name, by a name of the scenario's
	// own. The paths are text in the design's grammar.
	Schemas map[string]schemaText `json:"Schemas"`

	Scans []scan `json:"Scans"`
}

type schemaText struct {
	Fields     []string `json:"Fields,omitzero"`
	Volatile   []string `json:"Volatile,omitzero"`
	Secret     []string `json:"Secret,omitzero"`
	Ordered    []string `json:"Ordered,omitzero"`
	References []string `json:"References,omitzero"`
}

type scan struct {
	Units []sentUnit `json:"Units"`

	// Changes are what the design's rules log for the scan.
	Changes []change.Change `json:"Changes,omitzero"`
}

type sentUnit struct {
	Unit

	// SchemaName names one of the scenario's schemas.
	SchemaName string `json:"SchemaName"`

	// Records are what the unit sent. A record with no resource type, Sub Account or
	// Region has the unit's.
	Records []change.Version `json:"Records,omitzero"`
}

// Run plays every golden scenario into a ledger of its own, and fails the test where
// a scan logs other changes than the scenario holds. The order of the changes of two
// resources is not compared, and the order of the changes of one resource is.
func Run(t *testing.T, newLedger func(t *testing.T) Ledger) {
	t.Helper()

	files, err := fs.Glob(scenarios, "testdata/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("find the golden scenarios: %d files, error %v", len(files), err)
	}
	for _, file := range files {
		t.Run(strings.TrimSuffix(path.Base(file), ".json"), func(t *testing.T) {
			t.Parallel()

			play(t, read(t, file), newLedger(t))
		})
	}
}

func read(t *testing.T, file string) scenario {
	t.Helper()

	content, err := scenarios.ReadFile(file)
	if err != nil {
		t.Fatalf("read the scenario: %v", err)
	}
	var read scenario
	decoder := json.NewDecoder(strings.NewReader(string(content)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&read); err != nil {
		t.Fatalf("read the scenario %s: %v", file, err)
	}
	return read
}

func play(t *testing.T, played scenario, ledger Ledger) {
	t.Helper()

	schemas := map[string]change.Schema{}
	for name, schema := range played.Schemas {
		schemas[name] = change.Schema{
			Hash:   name,
			Fields: paths(t, schema.Fields), Volatile: paths(t, schema.Volatile),
			Secret:  paths(t, schema.Secret),
			Ordered: paths(t, schema.Ordered), References: paths(t, schema.References),
		}
	}
	for number, scan := range played.Scans {
		if err := ledger.BeginScan(t.Context()); err != nil {
			t.Fatalf("scan %d: begin the scan: %v", number+1, err)
		}
		for _, unit := range scan.Units {
			schema, known := schemas[unit.SchemaName]
			if !known {
				t.Fatalf("scan %d: the unit of %s names the schema %q, which the scenario does not hold", number+1, unit.CollectorId, unit.SchemaName)
			}
			unit.Schema = schema
			send(t, number+1, unit, ledger)
		}
		logged, err := ledger.Changes(t.Context())
		if err != nil {
			t.Fatalf("scan %d: read the changes: %v", number+1, err)
		}
		if got, want := written(t, logged), written(t, scan.Changes); got != want {
			t.Errorf("scan %d logged\n%swant\n%s", number+1, got, want)
		}
	}
}

// send hands one unit of a scan to the ledger.
func send(t *testing.T, number int, unit sentUnit, ledger Ledger) {
	t.Helper()

	for i := range unit.Records {
		fill(&unit.Records[i], unit.Unit)
	}
	if err := ledger.Unit(t.Context(), unit.Unit, unit.Records); err != nil {
		t.Fatalf("scan %d: the unit of %s in %s %s: %v", number, unit.CollectorId, unit.SubAccountId, unit.RegionId, err)
	}
}

// fill gives a record the unit's resource type and scope where the scenario leaves
// them out.
func fill(record *change.Version, unit Unit) {
	if record.ResourceType == "" {
		record.ResourceType = unit.ResourceTypes[0]
	}
	if record.SubAccountId == "" {
		record.SubAccountId = unit.SubAccountId
	}
	if record.RegionId == "" {
		record.RegionId = unit.RegionId
	}
}

func paths(t *testing.T, texts []string) []canon.Path {
	t.Helper()

	parsed := make([]canon.Path, 0, len(texts))
	for _, text := range texts {
		path, err := canon.ParsePath(text)
		if err != nil {
			t.Fatalf("read a path of the scenario: %v", err)
		}
		parsed = append(parsed, path)
	}
	return parsed
}

// written returns changes as text, one to a line, in the order of their ResourceIds.
// The changes of one resource keep the order they were logged in.
func written(t *testing.T, changes []change.Change) string {
	t.Helper()

	changes = slices.Clone(changes)
	slices.SortStableFunc(changes, func(a, b change.Change) int { return strings.Compare(a.ResourceId, b.ResourceId) })
	var text strings.Builder
	for _, logged := range changes {
		line, err := json.Marshal(logged)
		if err != nil {
			t.Fatalf("write a change: %v", err)
		}
		fmt.Fprintf(&text, "%s\n", line)
	}
	return text.String()
}
