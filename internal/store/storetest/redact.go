package storetest

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// redactTests returns the tests of Redact and NeedsRedaction.
func redactTests() map[string]func(*testing.T, *played) {
	return map[string]func(*testing.T, *played){
		"RedactEveryVersionAndDiff":           redactEverything,
		"RedactWithTheNewestPaths":            redactWithTheNewestPaths,
		"RedactMoreThanOneRead":               redactMoreThanOneRead,
		"RedactWhileAScanRuns":                redactWhileAScanRuns,
		"ARedactThatFails":                    redactThatFails,
		"ARedactAfterClose":                   redactAfterClose,
		"OtherRulesNeedARedaction":            otherRulesNeedARedaction,
		"ANewSecretPathNeedsARedaction":       newSecretPathNeedsARedaction,
		"ASecretPathOfAUnitThatStoredNothing": secretPathOfAUnitThatStoredNothing,
		"AnEarlierSchemaUsedAgain":            earlierSchemaUsedAgain,
		"ARefreshNeedsARedaction":             refreshNeedsARedaction,
		"AScanFromBeforeARedaction":           scanFromBeforeARedaction,
	}
}

// hunter is the text that the suite's rule finds, and hidden what it puts there.
const (
	hunter = "hunter2"
	hidden = "[hidden]"
)

var errRule = errors.New("the redaction rule fails here")

// ruled redacts as a rule for hunter would. It writes [declared] for a text at a secret
// path, each of which the suite has at the top of the properties.
func ruled(rules string) store.Redacting {
	return store.Redacting{
		RulesSHA256: rules,
		Version: func(version change.Version, schema change.Schema) (change.Version, error) {
			version.Properties = declared(hide(version.Properties), schema.Secret)
			tags := map[string]string{}
			for key, value := range version.Tags {
				tags[key] = string(hide(jsontext.Value(value)))
			}
			version.Tags = tags
			var err error
			version.ContentHash, err = schema.ContentHash(version)
			return version, err //nolint:wrapcheck // the store says what it did
		},
		Diff: func(entries []canon.Entry, schema change.Schema) ([]canon.Entry, error) {
			redacted := slices.Clone(entries)
			for i, entry := range redacted {
				redacted[i].Before, redacted[i].After = hide(entry.Before), hide(entry.After)
				if slices.ContainsFunc(schema.Secret, func(path canon.Path) bool { return entry.Path == "Properties."+path.String() }) {
					redacted[i].Before, redacted[i].After = jsontext.Value(`"[declared]"`), jsontext.Value(`"[declared]"`)
				}
			}
			return redacted, nil
		},
	}
}

func hide(value jsontext.Value) jsontext.Value {
	return bytes.ReplaceAll(value, []byte(hunter), []byte(hidden))
}

// declared puts [declared] in place of the texts at the paths.
func declared(properties jsontext.Value, secret []canon.Path) jsontext.Value {
	for _, path := range secret {
		before, after, found := bytes.Cut(properties, fmt.Appendf(nil, `"%s":"`, path))
		if found {
			_, after, _ = bytes.Cut(after, []byte(`"`))
			properties = fmt.Appendf(nil, `%s"%s":"[declared]"%s`, before, path, after)
		}
	}
	return properties
}

// endScans ends every scan that runs, as a scan does once its units have ended.
func (p *played) endScans() {
	p.t.Helper()

	scans, err := p.store.Scans(p.t.Context())
	if err != nil {
		p.t.Fatalf("Scans gave the error %v", err)
	}
	for _, scan := range scans {
		if scan.State != store.ScanRunning {
			continue
		}
		if err := errors.Join(p.store.Unlock(p.t.Context(), scan.ScanId), p.store.EndScan(p.t.Context(), scan.ScanId, store.ScanEnded, p.clock.next())); err != nil {
			p.t.Fatalf("scan %d did not end: %v", scan.ScanId, err)
		}
	}
}

// redact redacts the store with the suite's rule, and must read and change so many.
func (p *played) redact(rules string, want store.Redacted) {
	p.t.Helper()

	p.endScans()
	got, err := p.store.Redact(p.t.Context(), p.clock.next(), ruled(rules))
	if err != nil || got != want {
		p.t.Fatalf("Redact gave %+v and the error %v, want %+v", got, err, want)
	}
}

// wantDiff reads the one change that a scan logged, and must find its diff as wanted.
func (p *played) wantDiff(scanId int64, want string) {
	p.t.Helper()

	logged, err := p.store.Changes(p.t.Context(), scanId)
	if err != nil || len(logged) != 1 {
		p.t.Fatalf("scan %d logged %v, with the error %v, want one change", scanId, logged, err)
	}
	var got strings.Builder
	for _, entry := range logged[0].Diff {
		fmt.Fprintf(&got, "%s: %s, %s\n", entry.Path, entry.Before, entry.After)
	}
	if got.String() != want {
		p.t.Errorf("the diff of scan %d is\n%swant\n%s", scanId, got.String(), want)
	}
}

// wantCurrent reads the current version of thing/a, and must find its properties as
// wanted, under the content hash that they have.
func (p *played) wantCurrent(want string) {
	p.t.Helper()

	record, found := p.current(provider, "thing/a")
	if !found || string(record.Properties) != want {
		p.t.Fatalf("thing/a is there: %t, with the properties %s, want %s", found, record.Properties, want)
	}
	hash, err := p.schema().ContentHash(record.Version)
	if err != nil || hash != record.ContentHash {
		p.t.Errorf("the content hash is %x, want %x, with the error %v", record.ContentHash, hash, err)
	}
}

func tagged(value string) func(*store.Record) {
	return func(record *store.Record) { record.Tags = map[string]string{"Note": value} }
}

// redactEverything covers "Rule upgrades" under "Secret redaction" in the design: the
// rules are applied again to every stored version, the current one and those before it,
// and to the values in the diffs. The hashes follow, so that a scan which finds the same
// resource logs no change, and none is logged for the redaction. A second one finds
// nothing to change.
func redactEverything(t *testing.T, p *played) {
	t.Helper()

	onlyTagged := p.thing("thing/b", `{}`, tagged("is hunter2"))
	first := p.scan()
	p.complete(first, &run{records: []store.Record{p.thing("thing/a", `{"Key":"old hunter2"}`), onlyTagged}})
	second := p.scan()
	p.complete(second, &run{records: []store.Record{p.thing("thing/a", `{"Key":"new hunter2"}`), onlyTagged}})
	before := append(p.periods(first), p.periods(second)...)

	p.redact("rules", store.Redacted{Versions: 3, VersionsChanged: 3, Diffs: 1, DiffsChanged: 1})

	p.wantCurrent(`{"Key":"new [hidden]"}`)
	p.wantDiff(second, "Properties.Key: \"old [hidden]\", \"new [hidden]\"\n")
	if after := append(p.periods(first), p.periods(second)...); !slices.Equal(after, before) {
		t.Errorf("the change log is %v, want it as it was: %v", after, before)
	}
	if err := p.store.Check(t.Context()); err != nil {
		t.Errorf("Check gave the error %v", err)
	}
	p.redact("rules", store.Redacted{Versions: 3, Diffs: 1})

	third := p.scan()
	p.complete(third, &run{records: []store.Record{p.thing("thing/a", `{"Key":"new [hidden]"}`), p.thing("thing/b", `{}`, tagged("is [hidden]"))}})
	p.wantPeriods(third)
}

// secretly returns the suite's schema under another hash, with secret paths.
func (p *played) secretly(hash string, secret ...string) change.Schema {
	p.t.Helper()

	schema := p.schema()
	schema.Hash = hash
	for _, text := range secret {
		path, err := canon.ParsePath(text)
		if err != nil {
			p.t.Fatalf("ParsePath gave the error %v", err)
		}
		schema.Secret = append(schema.Secret, path)
	}
	return schema
}

// redactWithTheNewestPaths covers change rule 8 of the design: a version is redacted
// with the secret paths of the schema that its collector used last, also a version from
// before that one, and with those of its own schema. So is a diff.
func redactWithTheNewestPaths(t *testing.T, p *played) {
	t.Helper()

	first := p.scan()
	p.complete(first, &run{schema: p.secretly("v1", "Old"), records: []store.Record{p.thing("thing/a", `{"New":"n1","Old":"o1"}`)}})
	second := p.scan()
	p.complete(second, &run{schema: p.secretly("v1", "Old"), records: []store.Record{p.thing("thing/a", `{"New":"n2","Old":"o1"}`)}})
	// Another collector's paths are not this one's.
	p.complete(second, &run{collector: "t.zother", schema: p.secretly("z1", "Kept"), records: []store.Record{
		p.thing("other/z", `{"New":"n1"}`, func(record *store.Record) { record.ResourceType = "T::Other" }),
	}})
	third := p.scan()
	p.complete(third, &run{schema: p.secretly("v2", "New"), region: "r-2", records: []store.Record{p.thing("thing/b", `{"New":"n3"}`)}})

	p.redact("rules", store.Redacted{Versions: 4, VersionsChanged: 3, Diffs: 1, DiffsChanged: 1})

	p.wantCurrent(`{"New":"[declared]","Old":"[declared]"}`)
	if other, _ := p.current(provider, "other/z"); string(other.Properties) != `{"New":"n1"}` {
		t.Errorf("the properties of the other collector's resource are %s", other.Properties)
	}
}

// redactMoreThanOneRead covers the same as redactEverything for more versions than a
// backend reads at once.
func redactMoreThanOneRead(t *testing.T, p *played) {
	t.Helper()

	const things = 1000
	var records []store.Record
	for number := range things {
		records = append(records, p.thing(fmt.Sprintf("thing/%d", number), fmt.Sprintf(`{"Key":"%d hunter2"}`, number)))
	}
	p.complete(p.scan(), &run{records: records})

	p.redact("rules", store.Redacted{Versions: things, VersionsChanged: things})

	for number := range things {
		record, _ := p.current(provider, fmt.Sprintf("thing/%d", number))
		if want := fmt.Sprintf(`{"Key":"%d [hidden]"}`, number); string(record.Properties) != want {
			t.Fatalf("the properties of thing/%d are %s, want %s", number, record.Properties, want)
		}
	}
}

// redactWhileAScanRuns covers "Rule upgrades" in the design: a redaction does not begin
// while a scan runs, also one that holds no scan lock yet, unless the scan has not been
// heard of for so long that it is taken for dead.
func redactWhileAScanRuns(t *testing.T, p *played) {
	t.Helper()

	unit := &run{records: []store.Record{p.thing("thing/a", `{"Key":"hunter2"}`)}}
	p.complete(p.scan(), unit)
	p.endScans()
	scanId, begun := p.scanAt()
	refused := func(at time.Time) {
		_, err := p.store.Redact(t.Context(), at, ruled("rules"))
		running, runs := errors.AsType[*store.RunningError](err)
		if !runs || running.ScanId != scanId {
			t.Fatalf("Redact gave the error %v, want that scan %d runs", err, scanId)
		}
	}
	refused(begun)
	p.complete(scanId, unit)
	refused(unit.started.Add(store.StaleAfter))
	p.wantCurrent(`{"Key":"hunter2"}`)

	if _, err := p.store.Redact(t.Context(), unit.started.Add(store.StaleAfter+time.Second), ruled("rules")); err != nil {
		t.Fatalf("Redact after a scan that died gave the error %v", err)
	}
	p.wantCurrent(`{"Key":"[hidden]"}`)
}

// redactThatFails covers the same: a redaction that fails on one version leaves all of
// them as they were, and does not count as one.
func redactThatFails(t *testing.T, p *played) {
	t.Helper()

	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/a", `{"Key":"hunter2"}`), p.thing("thing/b", `{"Key":"hunter2"}`)}})
	p.needs("rules", true)
	p.endScans()
	failing := ruled("rules")
	whole := failing.Version
	failing.Version = func(version change.Version, schema change.Schema) (change.Version, error) {
		if version.ResourceId == "thing/b" {
			return change.Version{}, errRule
		}
		return whole(version, schema)
	}
	if _, err := p.store.Redact(t.Context(), p.clock.next(), failing); !errors.Is(err, errRule) {
		t.Fatalf("Redact gave the error %v, want that of the rule", err)
	}
	p.wantCurrent(`{"Key":"hunter2"}`)
	p.needs("rules", true)
}

// redactAfterClose covers the error of a closed store.
func redactAfterClose(t *testing.T, p *played) {
	t.Helper()

	if err := p.store.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	if _, err := p.store.Redact(t.Context(), p.clock.next(), ruled("rules")); !errors.Is(err, store.ErrClosed) {
		t.Errorf("Redact gave %v, want store.ErrClosed", err)
	}
	if _, err := p.store.NeedsRedaction(t.Context(), "rules"); !errors.Is(err, store.ErrClosed) {
		t.Errorf("NeedsRedaction gave %v, want store.ErrClosed", err)
	}
}

func (p *played) needs(rules string, want bool) {
	p.t.Helper()

	if got, err := p.store.NeedsRedaction(p.t.Context(), rules); err != nil || got != want {
		p.t.Errorf("NeedsRedaction with the rules %q gave %t and the error %v, want %t", rules, got, err, want)
	}
}

// ruledScan plays a scan that redacted with the rules, with one unit.
func (p *played) ruledScan(rules string, unit *run) {
	p.t.Helper()

	p.endScans()
	p.scanId = p.begun(store.NewScan{RulesSHA256: rules, Started: p.clock.next()})
	p.complete(p.scanId, unit)
}

// otherRulesNeedARedaction covers "Rule upgrades" in the design: a store needs to be
// redacted again while it holds a version that other rules redacted, and no longer once
// it was. A scan that stored nothing leaves nothing to redact.
func otherRulesNeedARedaction(t *testing.T, p *played) {
	t.Helper()

	p.needs("one", false)
	p.ruledScan("zero", &run{})
	p.needs("one", false)
	p.redact("zero", store.Redacted{})
	p.needs("one", false)
	p.ruledScan("one", &run{records: []store.Record{p.thing("thing/a", `{"Key":"1"}`)}})
	p.needs("one", false)
	p.needs("two", true)
	p.ruledScan("two", &run{records: []store.Record{p.thing("thing/a", `{"Key":"2"}`)}})
	p.needs("two", true)

	p.redact("two", store.Redacted{Versions: 2, Diffs: 1})
	p.needs("two", false)
	p.needs("three", true)
	p.ruledScan("three", &run{records: []store.Record{p.thing("thing/a", `{"Key":"3"}`)}})
	p.needs("three", true)
	p.redact("three", store.Redacted{Versions: 3, Diffs: 2})
	p.needs("three", false)
}

// newSecretPathNeedsARedaction covers change rule 8 of the design: a store needs to be
// redacted again when a collector declares a secret path that it did not declare for a
// stored version, and no longer once it was. A schema that only drops one, or differs in
// another list, asks for nothing.
func newSecretPathNeedsARedaction(t *testing.T, p *played) {
	t.Helper()

	things := func(schema change.Schema, properties string) *run {
		return &run{schema: schema, records: []store.Record{p.thing("thing/a", properties)}}
	}
	p.ruledScan("rules", things(p.secretly("v1", "Old"), `{"New":"1"}`))
	p.ruledScan("rules", things(p.secretly("v2"), `{"New":"2"}`))
	p.needs("rules", false)
	p.ruledScan("rules", things(p.secretly("v3", "New"), `{"New":"[declared]"}`))
	p.needs("rules", true)
	p.redact("rules", store.Redacted{Versions: 3, VersionsChanged: 2, Diffs: 1, DiffsChanged: 1})
	p.needs("rules", false)

	p.ruledScan("rules", things(p.secretly("v3", "New"), `{"New":"[declared]","Size":"1"}`))
	p.needs("rules", false)
	p.ruledScan("rules", things(p.secretly("v4", "New", "Size"), `{"New":"[declared]","Size":"[declared]"}`))
	p.needs("rules", true)
}

// secretPathOfAUnitThatStoredNothing covers the same: the schema that a collector used
// last counts also where its unit was denied, or found that the resources are gone.
func secretPathOfAUnitThatStoredNothing(t *testing.T, p *played) {
	t.Helper()

	p.ruledScan("rules", &run{schema: p.secretly("v1"), records: []store.Record{p.thing("thing/a", `{"New":"1","Size":"1"}`)}})
	p.needs("rules", false)
	p.ruledScan("rules", &run{schema: p.secretly("v2", "New"), outcome: store.Denied, failure: "denied"})
	p.needs("rules", true)
	p.redact("rules", store.Redacted{Versions: 1, VersionsChanged: 1})
	p.wantCurrent(`{"New":"[declared]","Size":"1"}`)
	p.needs("rules", false)
	p.ruledScan("rules", &run{schema: p.secretly("v3", "New", "Size")})
	p.needs("rules", true)
	p.redact("rules", store.Redacted{Versions: 1, VersionsChanged: 1})
	p.needs("rules", false)
}

// earlierSchemaUsedAgain covers the same: a collector can go back to a schema that it
// used before, as it does when a user installs an earlier plugin.
func earlierSchemaUsedAgain(t *testing.T, p *played) {
	t.Helper()

	p.ruledScan("rules", &run{schema: p.secretly("v1", "Key"), outcome: store.Denied, failure: "denied"})
	p.ruledScan("rules", &run{schema: p.secretly("v2"), records: []store.Record{p.thing("thing/a", `{"Key":"1"}`)}})
	p.needs("rules", false)
	p.ruledScan("rules", &run{schema: p.secretly("v1", "Key"), outcome: store.Denied, failure: "denied"})
	p.needs("rules", true)
	p.redact("rules", store.Redacted{Versions: 1, VersionsChanged: 1})
	p.wantCurrent(`{"Key":"[declared]"}`)
}

// refreshNeedsARedaction covers "Rule upgrades" in the design: a scan with other rules
// that logs no change can still write a volatile member of a version, with a secret in
// it. One that writes nothing asks for nothing.
func refreshNeedsARedaction(t *testing.T, p *played) {
	t.Helper()

	p.ruledScan("new", &run{records: []store.Record{p.thing("thing/a", `{"Seen":"1"}`)}})
	p.ruledScan("old", &run{records: []store.Record{p.thing("thing/a", `{"Seen":"1"}`)}})
	p.needs("new", false)
	p.ruledScan("old", &run{records: []store.Record{p.thing("thing/a", `{"Seen":"hunter2"}`)}})
	p.wantPeriods(p.scanId)
	p.needs("new", true)
	p.redact("new", store.Redacted{Versions: 1, VersionsChanged: 1})
	p.needs("new", false)
}

// scanFromBeforeARedaction covers the same: a scan that was taken for dead when a
// redaction ran, and was only slow, writes with its own rules after it.
func scanFromBeforeARedaction(t *testing.T, p *played) {
	t.Helper()

	p.scanId = p.begun(store.NewScan{RulesSHA256: "old", Started: p.clock.next()})
	unit := &run{records: []store.Record{p.thing("thing/a", `{"Key":"hunter2"}`)}}
	p.complete(p.scanId, unit)
	if _, err := p.store.Redact(t.Context(), unit.started.Add(store.StaleAfter+time.Second), ruled("new")); err != nil {
		t.Fatalf("Redact gave the error %v", err)
	}
	p.needs("new", false)
	p.complete(p.scanId, &run{region: "r-2", records: []store.Record{p.thing("thing/b", `{"Key":"hunter2"}`, func(record *store.Record) { record.RegionId = "r-2" })}})
	p.needs("new", true)
}
