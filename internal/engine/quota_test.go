package engine_test

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// TestQuotas covers "Quotas come from one hand-written collector" under "Provider plugin
// code structure" in the design: a collector with no resource type sends quotas, and its
// claim is for them. A new one logs nothing in the first scan, a changed one is Modified,
// and one that is no longer sent is Deleted.
func TestQuotas(t *testing.T) {
	t.Parallel()

	p := play(t)
	p.collector = plugin.Collector{CollectorId: "test.quota", ServiceName: "Test Quotas"}
	usage := 4.0
	send := func(quotas ...plugin.Quota) map[change.Type]int {
		p.scan()
		script := scripted{claim: true}
		for _, quota := range quotas {
			quota.SubAccountId, quota.RegionId, quota.ApiService = account, "region-1", "cages"
			script.records = append(script.records, quota)
		}
		unit := p.unit()
		unit.RegionId = "region-1"
		ended, err := engineOf(p, script).RunUnit(t.Context(), unit)
		if err != nil || ended.Outcome != store.Complete || ended.Records != len(quotas) {
			t.Fatalf("the unit ended as %+v with the error %v, want Complete with %d records", ended, err, len(quotas))
		}
		counts, err := p.store.CountChanges(t.Context(), p.scanId)
		if err != nil {
			t.Fatalf("CountChanges gave the error %v", err)
		}
		return counts
	}
	largest := plugin.Quota{QuotaId: "q-1", QuotaName: "Cages", QuotaLimit: 5, QuotaUnit: "Count", Adjustable: true}
	if logged := send(largest, plugin.Quota{QuotaId: "q-2", QuotaLimit: 7}); len(logged) != 0 {
		t.Errorf("the first scan logged %v, want nothing", logged)
	}
	largest.QuotaUsage = &usage
	if logged := send(largest); logged[change.Modified] != 1 || logged[change.Deleted] != 1 || len(logged) != 2 {
		t.Errorf("the second scan logged %v, want one Modified and one Deleted", logged)
	}
	quotas, err := p.store.Quotas(t.Context(), store.QuotaFilter{}, "SubAccountId", "RegionId", "ApiService", "QuotaId", "QuotaName", "QuotaLimit", "QuotaUsage", "QuotaUnit", "Adjustable")
	if err != nil || len(quotas.Rows) != 1 {
		t.Fatalf("Quotas gave %d rows and the error %v, want one row", len(quotas.Rows), err)
	}
	want := map[string]string{
		"SubAccountId": `"` + account + `"`, "RegionId": `"region-1"`, "ApiService": `"cages"`, "QuotaId": `"q-1"`, "QuotaName": `"Cages"`,
		"QuotaLimit": "5", "QuotaUsage": "4", "QuotaUnit": `"Count"`, "Adjustable": "true",
	}
	for name, value := range want {
		if got := quotas.Rows[0].Value(name); string(got) != value {
			t.Errorf("the quota has the %s %s, want %s", name, got, jsontext.Value(value))
		}
	}
}
