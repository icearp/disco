package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// ErrOutcome is the error for a text that names no outcome that a scan can fail on.
var ErrOutcome = errors.New("not an outcome that a scan can fail on")

// notFinished counts the units that a scan which was cut short did not come to, or did
// not bring to an end.
const notFinished = "NotFinished"

// Count is how often something was.
type Count struct {
	Name  string
	Count int
}

// Summary is what a scan did, in numbers.
type Summary struct {
	ScanId int64
	State  store.ScanState

	ScanStart, ScanEnd time.Time

	// Units counts the scan's units by outcome, and Changes its changes by type. Neither
	// names what there is none of.
	Units, Changes []Count

	// Uncounted says that the changes could not be counted, so that Changes says nothing.
	Uncounted bool
}

// Summary returns the scan in numbers.
func (r Report) Summary() Summary {
	units := map[string]int{}
	for _, result := range r.Results {
		if result.Attempts == 0 {
			units[notFinished]++
			continue
		}
		units[string(result.Ended.Outcome)]++
	}
	changes := map[string]int{}
	for changeType, count := range r.Changes {
		changes[string(changeType)] = count
	}
	return Summary{
		ScanId: r.ScanId, State: r.State, ScanStart: r.Began, ScanEnd: r.Ended, Uncounted: r.Changes == nil,
		Units: counted(units,
			string(store.Complete), string(store.Partial), string(store.Denied), string(store.NotEnabled),
			string(store.Unsupported), string(store.Failed), string(store.NotRun), notFinished),
		Changes: counted(changes,
			string(change.Discovered), string(change.Created), string(change.Modified), string(change.Replaced),
			string(change.Renamed), string(change.Moved), string(change.Rebaselined), string(change.Deleted)),
	}
}

// counted returns the counts that are not zero in the order of the names.
func counted(counts map[string]int, order ...string) []Count {
	var listed []Count
	for _, name := range order {
		if counts[name] > 0 {
			listed = append(listed, Count{name, counts[name]})
		}
	}
	return listed
}

// Complete says whether a unit ended with the whole of what it lists.
func Complete(result Result) bool { return result.Ended.Outcome == store.Complete }

// FailOn is a set of outcomes that a scan fails on.
type FailOn map[store.Outcome]bool

// ParseFailOn reads the names of outcomes, as in denied or not-run: the case of a
// letter and a hyphen do not count.
func ParseFailOn(names []string) (FailOn, error) {
	outcomes := []store.Outcome{store.Partial, store.Denied, store.NotEnabled, store.Unsupported, store.Failed, store.NotRun}
	failOn := FailOn{}
	for _, name := range names {
		found := false
		for _, outcome := range outcomes {
			if strings.EqualFold(strings.ReplaceAll(name, "-", ""), string(outcome)) {
				failOn[outcome], found = true, true
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: %q; the outcomes are partial, denied, not-enabled, unsupported, failed and not-run", ErrOutcome, Printable(name))
		}
	}
	return failOn, nil
}

// Count returns how many units of the report ended with an outcome of the set.
func (f FailOn) Count(report Report) int {
	count := 0
	for _, result := range report.Results {
		if f[result.Ended.Outcome] {
			count++
		}
	}
	return count
}
