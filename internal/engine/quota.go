package engine

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/icearp/disco/internal/canon"
	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
	"github.com/icearp/disco/plugin"
)

// ErrMisplacedQuota is the error of a quota from a collector that has resource types. The
// claim of such a collector is not for quotas, so one that it no longer sends would stay.
var ErrMisplacedQuota = errors.New("the quota comes from a collector that has resource types")

// quotaProperties is what the store keeps of a quota beside its name. The view
// CurrentQuota reads these names, and the diff of a quota has them.
type quotaProperties struct {
	Adjustable bool
	ApiService string
	QuotaId    string
	QuotaLimit float64
	QuotaUnit  string
	QuotaUsage *float64
}

// quotaSchema is the schema of every quota: the core makes the properties, so a plugin
// has no say in them, whatever its catalog entry says.
func quotaSchema(plugin.Collector) (change.Schema, error) {
	schema := change.Schema{Hash: "quota-1"}
	for _, name := range []string{"Adjustable", "ApiService", "QuotaId", "QuotaLimit", "QuotaUnit", "QuotaUsage"} {
		path, err := canon.ParsePath(name)
		if err != nil {
			return change.Schema{}, fmt.Errorf("the schema of a quota: %w", err)
		}
		schema.Fields = append(schema.Fields, path)
	}
	return schema, nil
}

// quotaAsResource returns a quota as the resource that the store keeps it as. A
// provider's ID of a quota is unique only within an account, a Region and a service, so
// the ResourceId has all four. A quota with no ID gets no ResourceId, which the store
// refuses.
func quotaAsResource(quota plugin.Quota) (plugin.Resource, error) {
	properties, err := json.Marshal(quotaProperties{
		Adjustable: quota.Adjustable, ApiService: quota.ApiService, QuotaId: quota.QuotaId,
		QuotaLimit: quota.QuotaLimit, QuotaUnit: quota.QuotaUnit, QuotaUsage: quota.QuotaUsage,
	})
	if err != nil {
		return plugin.Resource{}, fmt.Errorf("%w: a quota: %w", canon.ErrNotStorable, err)
	}
	resource := plugin.Resource{
		ResourceName: quota.QuotaName, ResourceType: store.QuotaType, SubAccountId: quota.SubAccountId, RegionId: quota.RegionId,
		Properties: properties,
	}
	if quota.QuotaId != "" {
		resource.ResourceId = strings.Join([]string{"quota", quota.SubAccountId, quota.RegionId, quota.ApiService, quota.QuotaId}, "/")
	}
	return resource, nil
}
