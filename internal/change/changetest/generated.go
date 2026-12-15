package changetest

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/icearp/disco/internal/canon/canontest"
	"github.com/icearp/disco/internal/change"
)

// pairCount is how many resources RunGenerated plays. Each is a unit of its own,
// because each has a schema of its own.
const pairCount = 300

// RunGenerated is the generated diff test of the design's section "Testing", played
// into a ledger: each generated resource is sent in one scan and, changed, in the
// next. The diff that the ledger gives back for the second scan, applied to the hash
// form of the old document, must give the hash form of the new one. So a backend fails
// here when the diff it reads back does not do that, as when it lost an entry or
// handed the rules another old version than it was sent. Not every pair differs, and a
// pair that does not must log nothing.
func RunGenerated(t *testing.T, ledger Ledger) {
	t.Helper()

	pairs := generate(t)
	pairs.play(t, ledger, 0)
	logged := map[string][]change.Change{}
	for _, entry := range pairs.play(t, ledger, 1) {
		logged[entry.ResourceId] = append(logged[entry.ResourceId], entry)
	}
	if len(logged) == 0 {
		t.Fatal("no generated pair differed, so the test compared nothing")
	}
	t.Logf("%d of the %d generated resources logged a change", len(logged), len(pairs))
	for _, pair := range pairs {
		pair.check(t, logged[pair.resourceId])
		delete(logged, pair.resourceId)
	}
	if len(logged) > 0 {
		t.Errorf("the second scan logged changes of %d resources that no unit sent", len(logged))
	}
}

// check fails the test unless the changes that the second scan logged for the pair are
// none where its two documents have one hash form, and otherwise one Modified change
// whose diff, applied to the old document, gives the new one.
func (p generatedPair) check(t *testing.T, logged []change.Change) {
	t.Helper()

	schema := p.unit.Schema
	before := canontest.HashForm(t, p.documents[0], schema.Volatile, schema.Ordered)
	after := canontest.HashForm(t, p.documents[1], schema.Volatile, schema.Ordered)
	if string(before) == string(after) {
		if len(logged) > 0 {
			t.Errorf("%s did not change, and the second scan logged\n%s", p.resourceId, written(t, logged))
		}
		return
	}
	if len(logged) != 1 || logged[0].ChangeType != change.Modified {
		t.Errorf("%s changed, and the second scan logged\n%swant one Modified change\nold %s\nnew %s",
			p.resourceId, written(t, logged), before, after)
		return
	}
	if got := canontest.Rebuilt(t, before, logged[0].Diff, schema.Ordered); string(got) != string(after) {
		t.Errorf("%s: the diff applied to the old document gives\n     %s\nwant %s\nold  %s", p.resourceId, got, after, before)
	}
}

// generatedPairs are the resources of RunGenerated.
type generatedPairs []generatedPair

func generate(t *testing.T) generatedPairs {
	t.Helper()

	g := canontest.NewGenerated(t)
	pairs := make(generatedPairs, 0, pairCount)
	for number := range pairCount {
		// Both documents are made before the schema is, because making one adds to the
		// paths of the schema.
		g.Forget()
		old := g.Object("", 3)
		changed := g.Changed(old, "", 3)
		volatile, ordered := g.Paths(t)
		pairs = append(pairs, generatedPair{
			unit: Unit{
				CollectorId: "t.thing", SubAccountId: "111122223333", RegionId: fmt.Sprintf("region-%03d", number),
				ResourceTypes: []string{"T::Thing"}, Outcome: "Complete",
				Schema: change.Schema{Hash: fmt.Sprintf("pair-%03d", number), Volatile: volatile, Ordered: ordered},
			},
			resourceId: fmt.Sprintf("thing/%03d", number),
			documents:  [2]map[string]any{old, changed},
		})
	}
	return pairs
}

// play plays one scan of every pair into a ledger and returns what the scan logged.
func (p generatedPairs) play(t *testing.T, into Ledger, scan int) []change.Change {
	t.Helper()

	if err := into.BeginScan(t.Context()); err != nil {
		t.Fatalf("scan %d: begin the scan: %v", scan+1, err)
	}
	for _, pair := range p {
		if err := into.Unit(t.Context(), pair.unit, []change.Version{pair.record(t, scan)}); err != nil {
			t.Fatalf("scan %d: the unit of %s: %v", scan+1, pair.resourceId, err)
		}
	}
	changes, err := into.Changes(t.Context())
	if err != nil {
		t.Fatalf("scan %d: read the changes: %v", scan+1, err)
	}
	return changes
}

// generatedPair is one generated resource: its unit, and its document in each of the
// two scans.
type generatedPair struct {
	unit       Unit
	resourceId string
	documents  [2]map[string]any
}

func (p generatedPair) record(t *testing.T, scan int) change.Version {
	t.Helper()

	properties, err := json.Marshal(p.documents[scan])
	if err != nil {
		t.Fatalf("write the generated document of %s: %v", p.resourceId, err)
	}
	return change.Version{
		ResourceId: p.resourceId, ResourceType: p.unit.ResourceTypes[0],
		SubAccountId: p.unit.SubAccountId, RegionId: p.unit.RegionId, Properties: properties,
	}
}
