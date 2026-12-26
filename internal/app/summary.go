package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/icearp/disco/internal/change"
	"github.com/icearp/disco/internal/store"
)

// ErrOutcome is the error for a text that names no outcome, or none that counts there.
var ErrOutcome = errors.New("not an outcome that can be given here")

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
	return Summary{
		ScanId: r.ScanId, State: r.State, ScanStart: r.Began, ScanEnd: r.Ended, Uncounted: r.Changes == nil,
		Units: countedUnits(units), Changes: countedChanges(r.Changes),
	}
}

func countedUnits(counts map[string]int) []Count {
	var order []string
	for _, outcome := range outcomes() {
		order = append(order, string(outcome))
	}
	return counted(counts, append(order, notFinished)...)
}

func countedChanges(changes map[change.Type]int) []Count {
	counts := map[string]int{}
	for changeType, count := range changes {
		counts[string(changeType)] = count
	}
	var order []string
	for _, changeType := range changeTypes() {
		order = append(order, string(changeType))
	}
	return counted(counts, order...)
}

// changeTypes returns the types of a change, in the order in which disco names them.
func changeTypes() []change.Type {
	return []change.Type{
		change.Discovered, change.Created, change.Modified, change.Replaced,
		change.Renamed, change.Moved, change.Rebaselined, change.Deleted,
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

// Outcomes is a set of outcomes.
type Outcomes map[store.Outcome]bool

// outcomes returns the outcomes, in the order that a summary has them.
func outcomes() []store.Outcome {
	return []store.Outcome{store.Complete, store.Partial, store.Denied, store.NotEnabled, store.Unsupported, store.Failed, store.NotRun}
}

// ParseFailOn reads the outcomes that a scan fails on. A unit that is complete is none.
func ParseFailOn(names []string) (Outcomes, error) {
	return parse(names, outcomes()[1:])
}

// ParseOutcomes reads outcomes.
func ParseOutcomes(names []string) (Outcomes, error) {
	return parse(names, outcomes())
}

// parse reads the names of outcomes, as in denied or not-run: the case of a letter and
// a hyphen do not count.
func parse(names []string, known []store.Outcome) (Outcomes, error) {
	parsed := Outcomes{}
	for _, name := range names {
		at := slices.IndexFunc(known, func(outcome store.Outcome) bool {
			return strings.EqualFold(strings.ReplaceAll(name, "-", ""), string(outcome))
		})
		if at < 0 {
			var written []string
			for _, outcome := range known {
				written = append(written, hyphenated(string(outcome)))
			}
			return nil, fmt.Errorf("%w: %q; give one of %s", ErrOutcome, Printable(name), strings.Join(written, ", "))
		}
		parsed[known[at]] = true
	}
	return parsed, nil
}

// hyphenated returns a name such as NotRun as a command line has it: not-run.
func hyphenated(name string) string {
	var written strings.Builder
	for index, letter := range name {
		if index > 0 && unicode.IsUpper(letter) {
			written.WriteByte('-')
		}
		written.WriteRune(unicode.ToLower(letter))
	}
	return written.String()
}

// Count returns how many units of the report ended with an outcome of the set.
func (o Outcomes) Count(report Report) int {
	count := 0
	for _, result := range report.Results {
		if o[result.Ended.Outcome] {
			count++
		}
	}
	return count
}
