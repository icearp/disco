package storetest

import (
	"slices"
	"testing"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// quotaTests are the tests of quotas. They cover the view CurrentQuota and the quotas of
// ChangeLog, under "The stable surface" in the design.
func quotaTests() map[string]func(*testing.T, *played) {
	return map[string]func(*testing.T, *played){
		"QuotasByUtilization": quotasByUtilization,
		"ChangesOfAQuota":     changesOfAQuota,
	}
}

// quota returns a record that is a quota.
func (p *played) quota(id, properties string) store.Record {
	return p.thing("quota/"+id, `{"QuotaId":"`+id+`",`+properties+`}`, func(record *store.Record) {
		record.ResourceType, record.ResourceName = store.QuotaType, "Quota "+id
	})
}

// quotasByUtilization covers the order of the quotas and the filter: the most used one is
// first, one with no usage is last, and no quota is a resource.
func quotasByUtilization(t *testing.T, p *played) {
	t.Helper()

	p.complete(p.scan(), &run{records: []store.Record{
		p.thing("thing/a", `{}`),
		p.quota("a-none", `"QuotaLimit":5`), p.quota("b-half", `"QuotaLimit":200,"QuotaUsage":100`), p.quota("c-most", `"QuotaLimit":10,"QuotaUsage":9`),
		p.quota("c-prime", `"QuotaLimit":100,"QuotaUsage":29`), p.quota("d-unused", `"QuotaLimit":10,"QuotaUsage":0`), p.quota("e-over", `"QuotaLimit":0,"QuotaUsage":1`), p.quota("f-zero", `"QuotaLimit":0,"QuotaUsage":0`),
	}})
	percent := func(value float64) *float64 { return &value }
	for _, one := range []struct {
		least *float64
		want  []string
	}{
		{nil, []string{`"e-over"`, `"c-most"`, `"b-half"`, `"c-prime"`, `"d-unused"`, `"f-zero"`, `"a-none"`}},
		{percent(0), []string{`"e-over"`, `"c-most"`, `"b-half"`, `"c-prime"`, `"d-unused"`, `"f-zero"`}},
		{percent(29), []string{`"e-over"`, `"c-most"`, `"b-half"`, `"c-prime"`}},
		{percent(50), []string{`"e-over"`, `"c-most"`, `"b-half"`}},
		{percent(90.5), []string{`"e-over"`}},
	} {
		quotas, err := p.store.Quotas(t.Context(), store.QuotaFilter{MinUtilization: one.least})
		if got := column(quotas, "QuotaId"); err != nil || !slices.Equal(got, one.want) {
			t.Errorf("Quotas gave %v and the error %v, want %v", got, err, one.want)
		}
		if len(quotas.Columns) != 12 {
			t.Errorf("a quota has the columns %v, want the 12 of the view", quotas.Columns)
		}
	}
	resources, err := p.store.Resources(t.Context(), store.ResourceFilter{}, "ResourceId")
	if got := column(resources, "ResourceId"); err != nil || !slices.Equal(got, []string{`"thing/a"`}) {
		t.Errorf("Resources gave %v and the error %v, want the thing alone", got, err)
	}
}

// changesOfAQuota covers what the change log says of a quota: nothing when it comes or goes,
// and when it is modified its ID, its name and paths that start at the quota.
func changesOfAQuota(t *testing.T, p *played) {
	t.Helper()

	quotas := func(records ...store.Record) *run {
		return &run{records: records, types: []string{store.QuotaType}}
	}
	p.complete(p.scan(), quotas(p.quota("a", `"QuotaLimit":5`), p.quota("b", `"QuotaLimit":5`)))
	p.complete(p.scan(), quotas(p.quota("a", `"QuotaLimit":6`), p.quota("c", `"QuotaLimit":5`)))
	p.wantStored(true, "quota/a", "quota/c")
	p.wantStored(false, "quota/b")
	changes, err := p.store.ChangeLog(t.Context(), store.ChangeFilter{Types: []change.Type{change.Discovered, change.Created, change.Deleted, change.Modified}},
		"ChangeType", "EntityType", "ResourceType", "ResourceId", "ResourceName", "QuotaId", "Diff")
	if err != nil {
		t.Fatalf("ChangeLog gave the error %v", err)
	}
	for name, want := range map[string][]string{
		"ChangeType": {`"Modified"`}, "EntityType": {`"Quota"`}, "ResourceType": {"null"}, "ResourceId": {"null"},
		"ResourceName": {`"Quota a"`}, "QuotaId": {`"a"`}, "Diff": {`[{"Path":"QuotaLimit","Before":5,"After":6}]`},
	} {
		if got := column(changes, name); !slices.Equal(got, want) {
			t.Errorf("the changes have the %s %v, want %v", name, got, want)
		}
	}
}
