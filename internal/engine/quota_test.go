package engine_test

import (
	"cmp"
	"encoding/json/jsontext"
	"testing"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// TestQuotas covers "Quotas come from one hand-written collector" under "Provider plugin
// code structure" in the design: a collector with no resource type sends quotas, and its
// claim is for them: one that is no longer sent goes. The change log has only the one that
// changed.
func TestQuotas(t *testing.T) {
	t.Parallel()

	p := play(t)
	p.collector = plugin.Collector{CollectorId: "test.quota", ServiceName: "Test Quotas"}
	usage := 4.0
	p.scan()
	const other = "444455556666"
	send := func(subAccount, region string, quotas ...plugin.Quota) map[change.Type]int {
		script := scripted{claim: true}
		for _, quota := range quotas {
			quota.SubAccountId, quota.RegionId, quota.ApiService = subAccount, region, cmp.Or(quota.ApiService, "cages")
			script.records = append(script.records, quota)
		}
		unit := p.unit()
		unit.SubAccountId, unit.RegionId = subAccount, region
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
	if logged := send(account, "region-1", largest, plugin.Quota{QuotaId: "q-2", QuotaLimit: 7}); len(logged) != 0 {
		t.Errorf("the first scan logged %v, want nothing", logged)
	}
	p.scan()
	largest.QuotaUsage = &usage
	if logged := send(account, "region-1", largest); logged[change.Modified] != 1 || len(logged) != 1 {
		t.Errorf("the second scan logged %v, want one Modified", logged)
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

	// The ID of a quota is unique only in a Sub Account, a Region and a service.
	if err = p.store.Lock(t.Context(), p.scanId, []store.SubAccount{{ServiceProviderName: provider, SubAccountId: other}}, p.now()); err != nil {
		t.Fatalf("Lock gave the error %v", err)
	}
	send(account, "region-1", largest, plugin.Quota{QuotaId: "q-1", ApiService: "birds"})
	send(account, "region-2", largest)
	send(other, "region-1", largest)
	if quotas, err = p.store.Quotas(t.Context(), store.QuotaFilter{}); err != nil || len(quotas.Rows) != 4 {
		t.Errorf("Quotas gave %d rows and the error %v, want four quotas with one ID", len(quotas.Rows), err)
	}
}
