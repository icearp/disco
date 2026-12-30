package store

import "math"

// Latest is the ScanId for a resource as it is now. Every scan's own ScanId is less.
const Latest int64 = math.MaxInt64

// Known is a resource that exists, or that existed once.
type Known struct {
	// ResourceKey names the resource in this store alone.
	ResourceKey int64

	ServiceProviderName string
	ResourceId          string
	FirstSeenScanId     int64
	LastSeenScanId      int64

	// DeletedScanId is the scan that found it gone, and 0 while it exists.
	DeletedScanId int64

	// NextResourceId is the ResourceId that it has since it was renamed or moved. It is
	// empty for a resource that was neither.
	NextResourceId string

	// PreviousResourceId is the ResourceId that it had before that, for one that has its
	// ResourceId since it was renamed or moved.
	PreviousResourceId string
}

// ExistedAt reports whether the inventory had the resource once a scan had ended.
func (k Known) ExistedAt(scanId int64) bool {
	return k.FirstSeenScanId <= scanId && (k.DeletedScanId == 0 || k.DeletedScanId > scanId)
}

// RelatedFilter says which relationships of a resource to list.
type RelatedFilter struct {
	// Out lists what the resource refers to, and its parent.
	Out bool

	// In lists what refers to the resource, and its children.
	In bool
}
