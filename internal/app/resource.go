package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/icearp/disco/internal/store"
)

// The errors of a command about one resource.
var (
	// ErrNoResource is the error for an ID that no resource has or had.
	ErrNoResource = errors.New("there is no such resource")

	// ErrChanged is the error for a resource in whose place a scan put another one while it
	// was read.
	ErrChanged = errors.New("a scan changed the resource while it was read; run the command again")
)

// SharedIdError is the error for an ID that more than one resource has.
type SharedIdError struct {
	Id string

	// ByProvider has the ResourceIds of the resources, each under the name of its service
	// provider.
	ByProvider map[string][]string
}

func (e *SharedIdError) Error() string {
	var lines strings.Builder
	for _, provider := range slices.Sorted(maps.Keys(e.ByProvider)) {
		for _, resourceId := range e.ByProvider[provider] {
			fmt.Fprintf(&lines, "\n  %s", Printable(resourceId))
			if len(e.ByProvider) > 1 {
				fmt.Fprintf(&lines, "  of %s", Printable(provider))
			}
		}
	}
	return fmt.Sprintf("more than one resource has the ID %s; give the ResourceId or the unique ID of one of them:%s", Printable(e.Id), lines.String())
}

// NotThenError is the error for an ID that no resource had at a scan.
type NotThenError struct {
	Id     string
	ScanId int64

	// Then are the ResourceIds, at that scan, of the resources that had the ID before a
	// rename or a move, or got it by one.
	Then []string

	// Known are the ResourceIds of the resources that have or had the ID.
	Known []string
}

func (e *NotThenError) Error() string {
	if len(e.Then) > 0 {
		return fmt.Sprintf("no resource had the ID %s as of scan %d. One that had it before or since had the ResourceId %s then", Printable(e.Id), e.ScanId, Printable(strings.Join(e.Then, " or ")))
	}
	return fmt.Sprintf("no resource with the ID %s was in the inventory as of scan %d", Printable(e.Id), e.ScanId)
}

// GoneError is the error for an ID whose resource existed once, and does not now or has
// another ResourceId now.
type GoneError struct {
	Id string

	// NextResourceId is the ResourceId that the resource has now, where it was renamed or
	// moved and still exists.
	NextResourceId string

	// ResourceId is the last one that the resource had, where it does not exist now.
	ResourceId string

	// DeletedScanId is the scan that found the resource gone, or under its next ResourceId.
	DeletedScanId int64

	// LastScanId is the last scan as of which the resource was there. It is 0 where there
	// is none, because one scan found it new and then gone.
	LastScanId int64

	// LastResourceId is the ResourceId that it had as of that scan.
	LastResourceId string

	// Replaced says that another resource has the ResourceId now.
	Replaced bool
}

func (e *GoneError) Error() string {
	if e.NextResourceId != "" {
		return fmt.Sprintf("the resource %s has another ResourceId since scan %d, %s", Printable(e.Id), e.DeletedScanId, Printable(e.NextResourceId))
	}
	text := fmt.Sprintf("the resource %s does not exist any more: scan %d found it gone", Printable(e.Id), e.DeletedScanId)
	switch {
	case e.Replaced:
		return text + ", and another resource has its ResourceId now, " + Printable(e.ResourceId)
	case e.ResourceId != e.Id:
		return text + " under the ResourceId " + Printable(e.ResourceId)
	}
	return text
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
// existed once and that Latest does not have, a *NotThenError for one that a scan does not
// have, and a *SharedIdError for an ID that several have.
func (d *Database) Resource(ctx context.Context, id string, scanId int64) (Row, error) {
	found, err := d.resourceAt(ctx, id, scanId)
	if err != nil {
		return Row{}, err
	}
	list, err := d.store.ResourceAsOf(ctx, found.ResourceKey, scanId)
	if err != nil {
		return Row{}, err //nolint:wrapcheck // it says what was read
	}
	if len(list.Rows) == 0 {
		if err = d.stillThere(ctx, id, scanId, found); err == nil {
			err = ErrChanged
		}
		return Row{}, err
	}
	return list.Rows[0], nil
}

// Related returns the relationships of a resource that exists, as Resource finds it.
func (d *Database) Related(ctx context.Context, id string, filter RelatedFilter) (List, error) {
	found, err := d.resourceAt(ctx, id, Latest)
	if err != nil {
		return List{}, err
	}
	list, err := d.store.Related(ctx, found.ResourceKey, filter)
	if err != nil {
		return List{}, err //nolint:wrapcheck // it says what was read
	}
	if len(list.Rows) == 0 {
		return list, d.stillThere(ctx, id, Latest, found)
	}
	return list, nil
}

// stillThere returns an error where the ID no longer names the resource that it named, so
// that a resource that a scan took out in the meantime is not taken for an empty one.
func (d *Database) stillThere(ctx context.Context, id string, scanId int64, found store.Known) error {
	now, err := d.resourceAt(ctx, id, scanId)
	if err == nil && now.ResourceKey != found.ResourceKey {
		return ErrChanged
	}
	return err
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
	known, err := d.withId(ctx, found.ResourceId)
	if err != nil {
		return List{}, err
	}
	known = slices.DeleteFunc(slices.Clone(known), func(one store.Known) bool { return one.ServiceProviderName != found.ServiceProviderName })
	return d.store.History(ctx, keysOf(known)) //nolint:wrapcheck // it says what was read
}

// withId returns the resources that have or had an ID as their ResourceId, and where there
// is none, those that have or had it as their unique ID.
func (d *Database) withId(ctx context.Context, id string) ([]store.Known, error) {
	known, err := d.store.Known(ctx, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // it says what was read
	}
	byResourceId := slices.DeleteFunc(slices.Clone(known), func(one store.Known) bool { return one.ResourceId != id })
	if len(byResourceId) > 0 {
		return byResourceId, nil
	}
	return known, nil
}

// resourceAt returns the resource that has an ID once a scan had ended. With a *GoneError it
// returns the resource that had the ID last.
func (d *Database) resourceAt(ctx context.Context, id string, scanId int64) (store.Known, error) {
	known, err := d.withId(ctx, id)
	if err != nil {
		return store.Known{}, err
	}
	if len(known) == 0 {
		return store.Known{}, fmt.Errorf("%w as %s in %s; disco resource list has the ResourceIds of those that it holds", ErrNoResource, Printable(id), d.path)
	}
	then := slices.DeleteFunc(slices.Clone(known), func(one store.Known) bool { return !one.ExistedAt(scanId) })
	if len(then) > 0 {
		return only(id, then)
	}
	if scanId != Latest {
		return store.Known{}, d.notThen(ctx, id, known, scanId)
	}
	return d.gone(ctx, id, known)
}

// notThen returns the error for resources of which none had the ID at a scan.
func (d *Database) notThen(ctx context.Context, id string, known []store.Known, scanId int64) error {
	renames, err := d.store.Renames(ctx, keysOf(known))
	if err != nil {
		return err //nolint:wrapcheck // it says what was read
	}
	e := &NotThenError{Id: id, ScanId: scanId}
	for _, one := range known {
		if !slices.Contains(e.Known, one.ResourceId) {
			e.Known = append(e.Known, one.ResourceId)
		}
		for _, other := range renames[one.ResourceKey] {
			if other.ExistedAt(scanId) && !slices.Contains(e.Then, other.ResourceId) {
				e.Then = append(e.Then, other.ResourceId)
			}
		}
	}
	return e
}

// gone returns, of resources of which none has the ID now, the one that had it last, and a
// *GoneError about it.
func (d *Database) gone(ctx context.Context, id string, known []store.Known) (store.Known, error) {
	renames, err := d.store.Renames(ctx, keysOf(known))
	if err != nil {
		return store.Known{}, err //nolint:wrapcheck // it says what was read
	}
	had, err := only(id, lastOfEach(known, renames))
	if err != nil {
		return store.Known{}, err
	}
	rows := renames[had.ResourceKey]
	if len(rows) == 0 {
		return store.Known{}, ErrChanged
	}
	last := rows[len(rows)-1]
	if last.ExistedAt(Latest) {
		return had, &GoneError{Id: id, NextResourceId: last.ResourceId, DeletedScanId: had.DeletedScanId}
	}
	e := &GoneError{Id: id, ResourceId: last.ResourceId, DeletedScanId: last.DeletedScanId}
	if err = d.addLastState(ctx, e, rows); err != nil {
		return store.Known{}, err
	}
	namesakes, err := d.withId(ctx, last.ResourceId)
	if err != nil {
		return store.Known{}, err
	}
	e.Replaced = slices.ContainsFunc(namesakes, func(one store.Known) bool {
		return one.ServiceProviderName == last.ServiceProviderName && one.ExistedAt(Latest)
	})
	return had, e
}

// lastOfEach returns the resources without those that another one of them came after: under
// the same ResourceId, or by a rename or a move.
func lastOfEach(known []store.Known, renames map[int64][]store.Known) []store.Known {
	renamed := map[int64]bool{}
	for _, one := range known {
		for _, joined := range renames[one.ResourceKey] {
			if joined.ResourceKey == one.ResourceKey {
				break // the rest came after it
			}
			renamed[joined.ResourceKey] = true
		}
	}
	// Two that had the same ResourceId had it one after the other, in the order of the keys.
	type name struct{ provider, resourceId string }
	usedAgain := map[name]bool{}
	var last []store.Known
	for _, one := range slices.Backward(known) {
		its := name{one.ServiceProviderName, one.ResourceId}
		if !usedAgain[its] && !renamed[one.ResourceKey] {
			last = append(last, one)
		}
		usedAgain[its] = true
	}
	return last
}

// addLastState adds the last scan as of which a resource was there, and the ResourceId that
// it had then. The rows are those that renames join, in their order.
func (d *Database) addLastState(ctx context.Context, e *GoneError, rows []store.Known) error {
	scans, err := d.store.Scans(ctx)
	if err != nil {
		return err //nolint:wrapcheck // it says what was read
	}
	for _, scan := range scans {
		for _, row := range rows {
			if scan.ScanId >= e.LastScanId && row.ExistedAt(scan.ScanId) {
				e.LastScanId, e.LastResourceId = scan.ScanId, row.ResourceId
			}
		}
	}
	return nil
}

func keysOf(known []store.Known) []int64 {
	var keys []int64
	for _, one := range known {
		keys = append(keys, one.ResourceKey)
	}
	return keys
}

// only returns the one resource of a list, or a *SharedIdError.
func only(id string, of []store.Known) (store.Known, error) {
	if len(of) == 1 {
		return of[0], nil
	}
	e := &SharedIdError{Id: id, ByProvider: map[string][]string{}}
	for _, one := range of {
		e.ByProvider[one.ServiceProviderName] = append(e.ByProvider[one.ServiceProviderName], one.ResourceId)
	}
	for _, ids := range e.ByProvider {
		slices.Sort(ids)
	}
	return store.Known{}, e
}
