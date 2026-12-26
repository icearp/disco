package storetest

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

func listTests() map[string]func(*testing.T, *played) {
	return map[string]func(*testing.T, *played){
		"TheResourcesThatAreListed": listedResources,
		"TheChangesThatAreListed":   listedChanges,
		"AListAfterClose":           listAfterClose,
		"TheScansWithGaps":          scansWithGaps,
	}
}

// column returns a column of a list as texts.
func column(list store.List, name string) []string {
	texts := []string{}
	for _, row := range list.Rows {
		texts = append(texts, string(row.Value(name)))
	}
	return texts
}

func tagged(pairs ...string) func(*store.Record) {
	return func(record *store.Record) {
		record.Tags = map[string]string{}
		for at := 0; at < len(pairs); at += 2 {
			record.Tags[pairs[at]] = pairs[at+1]
		}
	}
}

// listedResources covers "Views and queries" in the design's section "Data model": the
// resources that exist, with each filter, in the order that Resources promises.
func listedResources(t *testing.T, p *played) {
	t.Helper()

	in := func(subAccount string) func(*store.Record) {
		return func(record *store.Record) { record.SubAccountId = subAccount }
	}
	odd := `a"b.c\d é`
	one := p.scan()
	p.complete(one, &run{region: "r-2", records: []store.Record{
		p.thing("thing/b", `{"Size":1}`, tagged("env", "dev", odd, "x=1")), p.thing("thing/a", `{"Size":1}`, tagged("env", "dev", "team", "")),
	}})
	p.complete(one, &run{records: []store.Record{p.thing("thing/z", `{"Size":1}`, tagged("env", "prod")), p.thing("thing/gone", `{}`)}})
	p.complete(one, &run{subAccount: "000000000000", region: "r-2", records: []store.Record{p.thing("thing/y", `{}`, in("000000000000"))}})
	unread := func(record *store.Record) { record.Unread = jsontext.Value(`["t:GetThing"]`) }
	p.complete(p.scan(), &run{records: []store.Record{p.thing("thing/z", `{"Size":2}`, tagged("env", "prod"), unread)}})

	for name, test := range map[string]struct {
		filter store.ResourceFilter
		want   []string
	}{
		"none":            {store.ResourceFilter{}, []string{"thing/y", "thing/z", "thing/a", "thing/b"}},
		"Sub Account":     {store.ResourceFilter{SubAccountId: "000000000000"}, []string{"thing/y"}},
		"Region":          {store.ResourceFilter{RegionId: "r-2"}, []string{"thing/y", "thing/a", "thing/b"}},
		"type":            {store.ResourceFilter{ResourceType: "t::thing"}, []string{"thing/y", "thing/z", "thing/a", "thing/b"}},
		"other type":      {store.ResourceFilter{ResourceType: "T::Other"}, []string{}},
		"tag":             {store.ResourceFilter{Tags: []store.Tag{{Key: "env", Value: "dev"}}}, []string{"thing/a", "thing/b"}},
		"two tags":        {store.ResourceFilter{Tags: []store.Tag{{Key: "env", Value: "dev"}, {Key: odd, Value: "x=1"}}}, []string{"thing/b"}},
		"empty tag":       {store.ResourceFilter{Tags: []store.Tag{{Key: "team"}}}, []string{"thing/a"}},
		"tag in no case":  {store.ResourceFilter{Tags: []store.Tag{{Key: "env", Value: "Dev"}}}, []string{}},
		"Region and type": {store.ResourceFilter{RegionId: "r-1", ResourceType: "T::Thing"}, []string{}},
	} {
		listed, err := p.store.Resources(t.Context(), test.filter)
		if err != nil {
			t.Fatalf("%s: Resources gave the error %v", name, err)
		}
		want := []string{}
		for _, resourceId := range test.want {
			want = append(want, `"`+resourceId+`"`)
		}
		if got := column(listed, "ResourceId"); !slices.Equal(got, want) {
			t.Errorf("the filter %s lists %v, want %v", name, got, want)
		}
		if len(listed.Columns) != 31 {
			t.Errorf("the filter %s gives %d columns, want those of CurrentResource", name, len(listed.Columns))
		}
	}
	some, err := p.store.Resources(t.Context(), store.ResourceFilter{SubAccountId: "000000000000"}, "ResourceId", "RegionId")
	if err != nil || !slices.Equal(some.Columns, []string{"ResourceId", "RegionId"}) || !slices.Equal(column(some, "RegionId"), []string{`"r-2"`}) {
		t.Errorf("two columns are read as %v, with the error %v", some, err)
	}
	p.wantResourceRow(store.ResourceFilter{Tags: []store.Tag{{Key: "env", Value: "prod"}}},
		`"ResourceId":"thing/z"`, `"RegionId":null`, `"Tags":{"env":"prod"}`, `"Properties":{"Size":2}`, `"Unread":["t:GetThing"]`, `"UniqueId":null`, `"VersionNumber":2`)
}

// wantResourceRow checks members of the one resource that a filter lists, as JSON.
func (p *played) wantResourceRow(filter store.ResourceFilter, members ...string) {
	p.t.Helper()

	listed, err := p.store.Resources(p.t.Context(), filter)
	if err != nil || len(listed.Rows) != 1 {
		p.t.Fatalf("Resources lists %d resources with the error %v, want one", len(listed.Rows), err)
	}
	text, err := json.Marshal(listed.Rows[0])
	if err != nil {
		p.t.Fatalf("write the row: %v", err)
	}
	var row map[string]jsontext.Value
	if err := json.Unmarshal(text, &row); err != nil {
		p.t.Fatalf("read the row: %v", err)
	}
	for _, member := range members {
		var want map[string]jsontext.Value
		if err := json.Unmarshal([]byte("{"+member+"}"), &want); err != nil {
			p.t.Fatalf("read %s: %v", member, err)
		}
		for name, value := range want {
			if string(row[name]) != string(value) {
				p.t.Errorf("the row has the %s %s, want %s", name, row[name], value)
			}
		}
	}
}

// listedChanges covers the same section for the changes: each filter, and the latest
// first.
func listedChanges(t *testing.T, p *played) {
	t.Helper()

	first := run{records: []store.Record{p.thing("thing/a", `{"Size":1}`), p.thing("thing/b", `{"Size":1}`)}}
	one := p.scan()
	p.complete(one, &first)
	second := run{records: []store.Record{p.thing("thing/a", `{"Size":2}`)}}
	two := p.scan()
	p.complete(two, &second)

	all := []change.Type{change.Discovered, change.Modified, change.Deleted}
	for name, test := range map[string]struct {
		filter store.ChangeFilter
		want   []string
	}{
		"none":           {store.ChangeFilter{Types: all}, []string{`"Deleted"`, `"Modified"`, `"Discovered"`, `"Discovered"`}},
		"no type":        {store.ChangeFilter{}, []string{}},
		"type":           {store.ChangeFilter{Types: []change.Type{change.Modified}}, []string{`"Modified"`}},
		"after a scan":   {store.ChangeFilter{Types: all, AfterScanId: one}, []string{`"Deleted"`, `"Modified"`}},
		"after the last": {store.ChangeFilter{Types: all, AfterScanId: two}, []string{}},
		"from a time":    {store.ChangeFilter{Types: all, FoundFrom: second.ended.In(elsewhere())}, []string{`"Deleted"`, `"Modified"`}},
		"from later":     {store.ChangeFilter{Types: all, FoundFrom: second.ended.Add(time.Second)}, []string{}},
		"from the first": {store.ChangeFilter{Types: all, FoundFrom: first.ended}, []string{`"Deleted"`, `"Modified"`, `"Discovered"`, `"Discovered"`}},
	} {
		listed, err := p.store.ChangeLog(t.Context(), test.filter)
		if err != nil {
			t.Fatalf("%s: ChangeLog gave the error %v", name, err)
		}
		if got := column(listed, "ChangeType"); !slices.Equal(got, test.want) {
			t.Errorf("the filter %s lists %v, want %v", name, got, test.want)
		}
		if len(listed.Columns) != 16 {
			t.Errorf("the filter %s gives %d columns, want those of ChangeLog", name, len(listed.Columns))
		}
	}
	listed, err := p.store.ChangeLog(t.Context(), store.ChangeFilter{Types: []change.Type{change.Modified}}, "Diff")
	if err != nil {
		t.Fatalf("ChangeLog gave the error %v", err)
	}
	if got, want := column(listed, "Diff"), []string{`[{"Path":"Properties.Size","Before":1,"After":2}]`}; !slices.Equal(got, want) {
		t.Errorf("the diff is %v, want %v", got, want)
	}
}

// listAfterClose covers the lists of a store that was closed, as afterClose does for the
// other calls.
func listAfterClose(t *testing.T, p *played) {
	t.Helper()

	if err := p.store.Close(); err != nil {
		t.Fatalf("Close gave the error %v", err)
	}
	if _, err := p.store.Resources(t.Context(), store.ResourceFilter{}); !errors.Is(err, store.ErrClosed) {
		t.Errorf("Resources gave %v, want store.ErrClosed", err)
	}
	if _, err := p.store.ScansWithGaps(t.Context()); !errors.Is(err, store.ErrClosed) {
		t.Errorf("ScansWithGaps gave %v, want store.ErrClosed", err)
	}
	if _, err := p.store.ChangeLog(t.Context(), store.ChangeFilter{}); !errors.Is(err, store.ErrClosed) {
		t.Errorf("ChangeLog gave %v, want store.ErrClosed", err)
	}
}

// scansWithGaps covers the scans with a unit that did not read all: each once, the latest
// first. A unit of a service that is not there, or not switched on, has read all.
func scansWithGaps(t *testing.T, p *played) {
	t.Helper()

	unread := func(record *store.Record) { record.Unread = jsontext.Value(`["t:GetThing"]`) }
	var want []int64
	for _, one := range []struct {
		unit run
		gap  bool
	}{
		{run{outcome: store.Complete}, false},
		{run{outcome: store.Partial}, true},
		{run{outcome: store.Denied}, true},
		{run{outcome: store.NotEnabled}, false},
		{run{outcome: store.Unsupported}, false},
		{run{outcome: store.Failed}, true},
		{run{outcome: store.NotRun}, true},
		{run{records: []store.Record{p.thing("thing/a", `{}`, unread)}}, true},
	} {
		scanId, again := p.scan(), one.unit
		again.region = "r-2"
		p.complete(scanId, &one.unit)
		p.complete(scanId, &again)
		if one.gap {
			want = slices.Insert(want, 0, scanId)
		}
	}
	if got, err := p.store.ScansWithGaps(t.Context()); err != nil || !slices.Equal(got, want) {
		t.Errorf("the scans with gaps are %v with the error %v, want %v", got, err, want)
	}
}
