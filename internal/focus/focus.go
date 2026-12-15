// Package focus holds what the core takes from FOCUS, a billing specification. The
// design's section "FOCUS mapping" has the rule: where FOCUS defines a term, a column
// has the FOCUS column ID, and no other name for the same thing.
package focus

import "strings"

// The FOCUS 1.4 column IDs that the usual synonyms stand for.
const (
	SubAccountId        = "SubAccountId"
	ServiceProviderName = "ServiceProviderName"
	RegionId            = "RegionId"
	AvailabilityZone    = "AvailabilityZone"
	Tags                = "Tags"
)

// Synonym reports whether a column name is a usual synonym of a FOCUS term, and
// returns the FOCUS column ID to use in its place. It does not compare letter case,
// because SQLite does not compare it in the name of a column.
func Synonym(column string) (columnId string, isSynonym bool) {
	switch strings.ToLower(column) {
	case "accountid", "subscriptionid", "projectid":
		return SubAccountId, true
	case "providername":
		return ServiceProviderName, true
	case "location":
		return RegionId, true
	case "zone":
		return AvailabilityZone, true
	case "labels":
		return Tags, true
	}
	return "", false
}
