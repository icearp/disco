package main

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/plugin"
)

// countEvery is the time from one count of a scan's units to the next.
const countEvery = 10 * time.Second

// oneScan is a scan of a command line.
type oneScan struct {
	request app.Request

	// named tells the scan from the others of the command line, as in
	// "--profile dev: ". It is empty for the only one.
	named string

	// again gives the command that runs the scan again.
	again func() string
}

// scan runs one scan, says how it went and returns its exit code.
func (p *program) scan(ctx context.Context, scanner app.Scanner, one oneScan, failOn app.FailOn, wait bool) int {
	shown := &progress{say: p.say, every: countEvery}
	if !p.globals.quiet {
		scanner.Planned, scanner.Settled = shown.planned, shown.settled
	}
	if wait {
		scanner.Wait = &app.Wait{Every: lookAgain, Tell: func(lock app.LockedError) {
			p.say("%sWaiting for scan %d, which has %s locked.", one.named, lock.ScanId, place(&lock))
		}}
	}
	report, err := scanner.Start(ctx, one.request)
	shown.end()

	if locked, held := errors.AsType[*app.LockedError](report.Stopped); held {
		p.say("error: %sscan %d has %s locked, and was last heard of at %s. Nothing was scanned. Run this when that scan has ended, or give --wait:\n  %s",
			one.named, locked.ScanId, place(locked), locked.Heartbeat.Format(time.RFC3339), one.again())
		p.sayAlso(one, report.Also)
		return exitLocked
	}
	if report.ScanId != 0 {
		if unprinted := p.summarise(report.Summary()); unprinted != nil {
			err, report.Also = errors.Join(err, unprinted), errors.Join(report.Also, unprinted)
		}
	}
	if err != nil {
		return p.failed(report, err, one)
	}
	if count := failOn.Count(report); count > 0 {
		p.say("error: %s%s of the scan's units ended with an outcome that --fail-on names", one.named, grouped(count))
		return exitFailOn
	}
	return 0
}

// place names the Sub Account of a lock.
func place(lock *app.LockedError) string {
	return "the Sub Account " + app.Printable(lock.SubAccountId) + " of " + app.Printable(lock.ServiceProviderName)
}

// failed says what went wrong with a scan, and returns the exit code. What stopped the
// scan first decides: an interrupt after expired credentials changes nothing, and
// neither do credentials that expire after an interrupt.
func (p *program) failed(report app.Report, err error, one oneScan) int {
	kept := "Nothing was scanned."
	if report.ScanId != 0 {
		kept = "The units that finished are kept."
	}
	switch {
	case report.State == app.ScanEnded:
		p.sayError(one.named, err, "The scan ran to its end, and what it found is kept.")
		return exitError
	case errors.Is(report.Stopped, plugin.ErrCredentialsExpired):
		whose := "the credentials"
		if report.PrincipalId != "" {
			whose += " of " + app.Printable(report.PrincipalId)
		}
		p.say("error: %s%s expired. %s Sign in again, and then run:\n  %s", one.named, whose, kept, one.again())
		p.sayAlso(one, report.Also)
		return exitExpired
	case errors.Is(report.Stopped, context.Canceled):
		p.say("%sInterrupted. %s To scan again, run:\n  %s", one.named, kept, one.again())
		p.sayAlso(one, report.Also)
		return exitInterrupted
	case report.ScanId == 0:
		// The command line can be what is wrong, so it is not printed to be run again.
		p.sayError(one.named, err, kept)
		return exitError
	}
	p.sayError(one.named, err, kept+" To scan again, run:\n  "+one.again())
	return exitError
}

// sayAlso says what else went wrong, after a message on what stopped the scan.
func (p *program) sayAlso(one oneScan, also error) {
	if also != nil {
		p.sayError(one.named, also, "")
	}
}

// summarise prints what a scan did, on stdout.
func (p *program) summarise(summary app.Summary) error {
	if p.globals.output == asJSON {
		return p.summariseAsJSON(summary)
	}
	ended := "ended"
	if summary.State != app.ScanEnded {
		ended = "was cut short"
	}
	changes := listed(summary.Changes)
	if summary.Uncounted {
		changes = "not counted"
	}
	_, err := fmt.Fprintf(p.stdout, "Scan %d %s after %s\nUnits: %s\nChanges: %s\n",
		summary.ScanId, ended, summary.ScanEnd.Sub(summary.ScanStart).Round(time.Second), listed(summary.Units), changes)
	if err != nil {
		return fmt.Errorf("print the summary: %w", err)
	}
	return nil
}

// scanSummary is a summary as JSON. Units and Changes have a member for each outcome
// and each type of change that there is one of. Changes is null where the changes could
// not be counted.
type scanSummary struct {
	ScanId    int64          `json:"ScanId"`
	State     string         `json:"State"`
	ScanStart time.Time      `json:"ScanStart"`
	ScanEnd   time.Time      `json:"ScanEnd"`
	Units     map[string]int `json:"Units"`
	Changes   map[string]int `json:"Changes"`
}

func (p *program) summariseAsJSON(summary app.Summary) error {
	printed := scanSummary{
		ScanId: summary.ScanId, State: string(summary.State),
		ScanStart: summary.ScanStart.UTC().Truncate(time.Second), ScanEnd: summary.ScanEnd.UTC().Truncate(time.Second),
		Units: map[string]int{}, Changes: map[string]int{},
	}
	for _, count := range summary.Units {
		printed.Units[count.Name] = count.Count
	}
	for _, count := range summary.Changes {
		printed.Changes[count.Name] = count.Count
	}
	if summary.Uncounted {
		printed.Changes = nil
	}
	text, err := json.Marshal(printed, json.Deterministic(true), json.FormatNilMapAsNull(true))
	if err != nil {
		return fmt.Errorf("print the summary: %w", err)
	}
	if _, err := p.stdout.Write(append(text, '\n')); err != nil {
		return fmt.Errorf("print the summary: %w", err)
	}
	return nil
}

// listed returns counts as in "1,902 complete, 8 not run", or none.
func listed(counts []app.Count) string {
	var parts []string
	for _, count := range counts {
		parts = append(parts, grouped(count.Count)+" "+spoken(count.Name))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// spoken returns a name such as NotRun as words: not run.
func spoken(name string) string {
	var words strings.Builder
	for index, letter := range name {
		if index > 0 && letter >= 'A' && letter <= 'Z' {
			words.WriteByte(' ')
		}
		words.WriteRune(letter)
	}
	return strings.ToLower(words.String())
}

// grouped returns a number with a comma between its thousands.
func grouped(number int) string {
	digits := strconv.Itoa(number)
	for at := len(digits) - 3; at > 0; at -= 3 {
		digits = digits[:at] + "," + digits[at:]
	}
	return digits
}

// progress says how a scan goes: a line for each unit that did not end complete, and a
// count from time to time.
type progress struct {
	say   func(format string, args ...any)
	every time.Duration // from one count to the next

	mu                      sync.Mutex
	units, ended, resources int

	stop     chan struct{}
	counting sync.WaitGroup
}

// planned starts the count. A scan that lost a lock to another begins again, and so
// does its count.
func (g *progress) planned(_ int64, units int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.units, g.ended, g.resources = units, 0, 0
	if g.stop != nil {
		return
	}
	g.stop = make(chan struct{})
	g.counting.Go(func() { g.count(time.NewTicker(g.every)) })
}

func (g *progress) settled(result app.Result) {
	g.mu.Lock()
	g.ended++
	g.resources += result.Ended.Records
	g.mu.Unlock()
	if app.Complete(result) {
		return
	}
	region := result.Unit.RegionId
	if region == "" {
		region = "global"
	}
	g.say("%s  %s %s %s", result.Ended.Outcome, app.Printable(result.Unit.SubAccountId), app.Printable(region), app.Printable(result.Unit.Collector.CollectorId))
}

func (g *progress) count(ticker *time.Ticker) {
	defer ticker.Stop()
	for {
		select {
		case <-g.stop:
			return
		case <-ticker.C:
		}
		g.mu.Lock()
		units, ended, resources := g.units, g.ended, g.resources
		g.mu.Unlock()
		g.say("%s of %s units, %s resources", grouped(ended), grouped(units), grouped(resources))
	}
}

// end ends the count.
func (g *progress) end() {
	if g.stop != nil {
		close(g.stop)
		g.counting.Wait()
	}
}
