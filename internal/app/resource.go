package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/icearp/disco/internal/store"
)

// The errors of a command about one resource.
var (
	// ErrNoResource is the error for an ID that no resource has or had.
	ErrNoResource = errors.New("there is no such resource")

	// ErrSharedId is the error for a unique ID that more than one resource has.
	ErrSharedId = errors.New("more than one resource has this ID")

	// ErrNotThen is the error for a resource that the inventory did not have at a scan.
	ErrNotThen = errors.New("the resource was not in the inventory then")
)

// GoneError is the error for a resource that existed once, and does not now.
type GoneError struct {
	ResourceId string

	// DeletedScanId is the scan that found it gone.
	DeletedScanId int64

	// LastScanId is a scan as of which the resource was there in its last state. It is 0
	// where there is none, because the scan that found it gone had found it new.
	LastScanId int64

	// NextResourceId is the ResourceId that the resource has since it was renamed or moved,
	// where it was.
	NextResourceId string
}

func (e *GoneError) Error() string {
	if e.NextResourceId != "" {
		return fmt.Sprintf("the resource %s has another ResourceId since scan %d: %s", Printable(e.ResourceId), e.DeletedScanId, Printable(e.NextResourceId))
	}
	return fmt.Sprintf("the resource %s does not exist any more: scan %d found it gone", Printable(e.ResourceId), e.DeletedScanId)
}

// Latest stands for the inventory as it is now, where a scan's number is asked for.
const Latest = store.Latest

// RelatedFilter says which relationships of a resource to list.
type RelatedFilter = store.RelatedFilter

// AsOf returns the scan that a text names: the one with that number, or the last one that
// had ended at that time. A day is its start in UTC.
func (d *Database) AsOf(ctx context.Context, text string) (ScanRow, error) {
	scanId, at, err := parseSince(text)
	if err != nil {
		return ScanRow{}, err
	}
	if scanId != 0 {
		var scan store.Scan
		if scan, err = d.scan(ctx, scanId); err != nil {
			return ScanRow{}, err
		}
		return scanRow(scan.AsOf(time.Now())), nil
	}
	scans, err := d.Scans(ctx)
	if err != nil {
		return ScanRow{}, err
	}
	for _, scan := range scans {
		if scan.ScanEnd != nil && !scan.ScanEnd.After(at) {
			return scan, nil
		}
	}
	return ScanRow{}, fmt.Errorf("%w that had ended at %s in %s; disco scan list has those that it holds", ErrNoScan, text, d.path)
}

// Resource returns a resource as the inventory had it once a scan had ended, or as it is
// now for Latest. The ID is its ResourceId or its unique ID. The row has the columns of the
// view CurrentResource, and Relationships. The error is a *GoneError for a resource that
// existed once and that Latest does not have, and ErrNotThen for one that a scan does not
// have.
func (d *Database) Resource(ctx context.Context, id string, scanId int64) (Row, error) {
	found, err := d.resourceAt(ctx, id, scanId)
	if err != nil {
		return Row{}, err
	}
	list, err := d.store.ResourceAsOf(ctx, found.ResourceKey, scanId)
	if err != nil {
		return Row{}, err //nolint:wrapcheck // it says what was read
	}
	if len(list.Rows) != 1 {
		return Row{}, fmt.Errorf("a scan changed the resource %s while it was read; run the command again", Printable(id))
	}
	return list.Rows[0], nil
}

// Related returns the relationships of a resource that exists, as Resource finds it.
func (d *Database) Related(ctx context.Context, id string, filter RelatedFilter) (List, error) {
	found, err := d.resourceAt(ctx, id, Latest)
	if err != nil {
		return List{}, err
	}
	return d.store.Related(ctx, found.ResourceKey, filter) //nolint:wrapcheck // it says what was read
}

// History returns the changes of a resource that exists or existed, the latest first, with
// the columns of the view ChangeLog. It has those of every resource that had the
// ResourceId, and those from before a rename or a move.
func (d *Database) History(ctx context.Context, id string) (List, error) {
	found, err := d.resourceAt(ctx, id, Latest)
	var gone *GoneError
	if err != nil && !errors.As(err, &gone) {
		return List{}, err
	}
	resourceId, provider := found.ResourceId, found.ServiceProviderName
	all, err := d.store.Known(ctx, resourceId)
	if err != nil {
		return List{}, err //nolint:wrapcheck // it says what was read
	}
	var keys []int64
	for _, one := range all {
		if one.ResourceId == resourceId && one.ServiceProviderName == provider {
			keys = append(keys, one.ResourceKey)
		}
	}
	return d.store.History(ctx, keys) //nolint:wrapcheck // it says what was read
}

// resourceAt returns the resource that has an ID as its ResourceId, or else as its unique
// ID, once a scan had ended. With a *GoneError it returns the resource that is gone.
func (d *Database) resourceAt(ctx context.Context, id string, scanId int64) (store.Known, error) {
	known, err := d.store.Known(ctx, id)
	if err != nil {
		return store.Known{}, err //nolint:wrapcheck // it says what was read
	}
	hasOther := func(one store.Known) bool { return one.ResourceId != id }
	if !slices.ContainsFunc(known, func(one store.Known) bool { return one.ResourceId == id }) {
		hasOther = func(store.Known) bool { return false }
	}
	known = slices.DeleteFunc(known, hasOther)
	if len(known) == 0 {
		return store.Known{}, fmt.Errorf("%w as %s in %s; disco resource list has the ResourceIds of those that it holds", ErrNoResource, Printable(id), d.path)
	}
	then := slices.DeleteFunc(slices.Clone(known), func(one store.Known) bool { return !one.ExistedAt(scanId) })
	if len(then) > 0 {
		return only(id, then)
	}
	if scanId != Latest {
		return store.Known{}, fmt.Errorf("%w: %s, as of scan %d", ErrNotThen, Printable(id), scanId)
	}
	return lastGone(id, known)
}

// only returns the one resource of a list, or ErrSharedId.
func only(id string, of []store.Known) (store.Known, error) {
	if len(of) == 1 {
		return of[0], nil
	}
	var lines strings.Builder
	for _, one := range of {
		fmt.Fprintf(&lines, "\n  %s", Printable(one.ResourceId))
	}
	return store.Known{}, fmt.Errorf("%w, %s; give the ResourceId of one of them:%s", ErrSharedId, Printable(id), lines.String())
}

// lastGone returns, of resources that are all gone, the one that was there last, and a
// *GoneError about it. One that was renamed or moved counts only where no other is left,
// because it goes on under its new ResourceId.
func lastGone(id string, gone []store.Known) (store.Known, error) {
	ended := slices.DeleteFunc(slices.Clone(gone), func(one store.Known) bool { return one.NextResourceId != "" })
	if len(ended) == 0 {
		ended = gone
	}
	// The ones with one ResourceId were there one after the other.
	last := map[string]store.Known{}
	for _, one := range ended {
		if one.DeletedScanId >= last[one.ResourceId].DeletedScanId {
			last[one.ResourceId] = one
		}
	}
	ended = slices.DeleteFunc(ended, func(one store.Known) bool { return last[one.ResourceId] != one })
	found, err := only(id, ended)
	if err != nil {
		return store.Known{}, err
	}
	e := &GoneError{ResourceId: found.ResourceId, DeletedScanId: found.DeletedScanId, NextResourceId: found.NextResourceId}
	if found.LastSeenScanId < found.DeletedScanId {
		e.LastScanId = found.LastSeenScanId
	}
	return found, e
}
