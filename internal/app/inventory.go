package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// The errors of the filters of a list.
var (
	// ErrTag is the error for a text that is no tag.
	ErrTag = errors.New("not a tag, which is written key=value")

	// ErrSince is the error for a text that names neither a scan nor a time.
	ErrSince = errors.New("neither the number of a scan nor a time, such as 2026-12-24 or 2026-12-24T18:00:00Z")

	// ErrChangeType is the error for a text that names no type of change.
	ErrChangeType = errors.New("not a type of change")
)

// List is a list of rows with the columns of one of the database's views.
type List = store.List

// Row is a row of a List.
type Row = store.Row

// ResourceFilter says which resources to list.
type ResourceFilter = store.ResourceFilter

// Resources returns the resources that exist, as the last scan of each found them, with
// the named columns, or with all of them where none is named.
func (d *Database) Resources(ctx context.Context, filter ResourceFilter, columns ...string) (List, error) {
	return d.store.Resources(ctx, filter, columns...) //nolint:wrapcheck // it says what was read
}

// QuotaFilter says which quotas to list.
type QuotaFilter = store.QuotaFilter

// Quotas returns the quotas that exist, the most used first, with the named columns, or
// with all of them where none is named.
func (d *Database) Quotas(ctx context.Context, filter QuotaFilter, columns ...string) (List, error) {
	return d.store.Quotas(ctx, filter, columns...) //nolint:wrapcheck // it says what was read
}

// WithGaps returns the numbers of the scans that did not read all that they were to read,
// the latest first: those that did not run to their end, and those with a unit that says so.
// With since they are those that Changes covers with it.
func (d *Database) WithGaps(ctx context.Context, since string) ([]int64, error) {
	after, from, err := parseSince(since)
	if err != nil {
		return nil, err
	}
	scans, err := d.Scans(ctx)
	if err != nil {
		return nil, err
	}
	unread, err := d.store.ScansWithGaps(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // it says what was read
	}
	var gaps []int64
	for _, scan := range scans {
		covered := scan.ScanId > after && (scan.ScanEnd == nil || !scan.ScanEnd.Before(from))
		if covered && (scan.State != ScanEnded || slices.Contains(unread, scan.ScanId)) {
			gaps = append(gaps, scan.ScanId)
		}
	}
	return gaps, nil
}

// ParseTags reads tags that are written key=value. A key ends at the first equals sign,
// and a value may be empty.
func ParseTags(texts []string) ([]store.Tag, error) {
	var tags []store.Tag
	for _, text := range texts {
		key, value, found := strings.Cut(text, "=")
		if !found || key == "" {
			return nil, fmt.Errorf("%q is %w", text, ErrTag)
		}
		tags = append(tags, store.Tag{Key: key, Value: value})
	}
	return tags, nil
}

// Changes returns the changes of the types, the latest first. With since they are those
// of the scans after the one with that number, or those found at that time or later. With
// no type they are those of every type but Rebaselined, which is no change in the
// account. They have the named columns, or all of them where none is named.
func (d *Database) Changes(ctx context.Context, since string, types []change.Type, columns ...string) (List, error) {
	if len(types) == 0 {
		types = slices.DeleteFunc(changeTypes(), func(one change.Type) bool { return one == change.Rebaselined })
	}
	filter := store.ChangeFilter{Types: types}
	var err error
	if filter.AfterScanId, filter.FoundFrom, err = parseSince(since); err != nil {
		return List{}, err
	}
	if filter.AfterScanId != 0 {
		if _, err = d.scan(ctx, filter.AfterScanId); err != nil {
			return List{}, err
		}
	}
	return d.store.ChangeLog(ctx, filter, columns...) //nolint:wrapcheck // it says what was read
}

// parseSince reads the number of a scan, or a time. A day is its start in UTC. An empty
// text is neither.
func parseSince(text string) (scanId int64, from time.Time, err error) {
	if text == "" {
		return 0, time.Time{}, nil
	}
	if scanId, err = strconv.ParseInt(text, 10, 64); err == nil && scanId > 0 {
		return scanId, time.Time{}, nil
	}
	for _, layout := range []string{time.DateOnly, time.RFC3339} {
		if from, err = time.Parse(layout, text); err == nil {
			return 0, from, nil
		}
	}
	return 0, time.Time{}, fmt.Errorf("%q is %w", text, ErrSince)
}

// ParseChangeTypes reads the names of types of change, in any letter case.
func ParseChangeTypes(names []string) ([]change.Type, error) {
	var types []change.Type
	for _, name := range names {
		at := slices.IndexFunc(changeTypes(), func(one change.Type) bool { return strings.EqualFold(string(one), name) })
		if at < 0 {
			var known []string
			for _, one := range changeTypes() {
				known = append(known, strings.ToLower(string(one)))
			}
			return nil, fmt.Errorf("%q is %w; the types are %s", name, ErrChangeType, strings.Join(known, ", "))
		}
		types = append(types, changeTypes()[at])
	}
	return types, nil
}
