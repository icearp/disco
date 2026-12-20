package app_test

import (
	"errors"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/internal/store"
)

// TestThePrintedStartCommand covers the rule on error messages that a printed command
// is ready to run: a POSIX shell reads the `disco scan start` line that a refused
// resume prints back as the plugin's key, the flags of the scan's request and the
// provider's options, word for word, with control characters left out. As "Long scans
// resume" under "CLI surface" has it, the line carries the concurrency and the unit
// time-out that the resume was given in place of the scan's own. The commands are not
// built, so the test runs the line with printf in their place.
func TestThePrintedStartCommand(t *testing.T) {
	t.Parallel()

	five, long := 5, 10*time.Minute
	for name, test := range map[string]struct {
		pace app.Pace
		want []string
	}{
		"ThePaceOfTheScan": {want: []string{"--concurrency", "3", "--unit-timeout", "1m30s"}},
		"ThePaceOfTheResume": {
			pace: app.Pace{Concurrency: &five, UnitTimeout: &long},
			want: []string{"--concurrency", "5", "--unit-timeout", "10m0s"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			printedStartCommand(t, test.pace, test.want)
		})
	}
}

// printedStartCommand has a resume with pace refused for a changed build of the
// plugin, and checks the words of the start command that it prints. pace is the words
// of the concurrency and the unit time-out among them.
func printedStartCommand(t *testing.T, given app.Pace, pace []string) {
	t.Helper()

	p := play(t)
	stored := `{"Request": {
		"Options": {"profile": "it's a $(test)", "=ls": "` + "`x`" + `;y", "empty": ""},
		"Only": {
			"SubAccounts": ["123456789012"], "Regions": ["eu-west-1", "$HOME"],
			"Services": ["a b\\c"], "ResourceTypes": ["red\u001b[31m\u009bred"]
		},
		"Concurrency": 3,
		"UnitTimeout": "1m30s"
	}, "Places": []}`
	scanId, err := p.store.BeginScan(t.Context(), store.NewScan{
		ServiceProviderName: "Fake", PrincipalId: "fake:principal/tester", PluginVersion: version, PluginSHA256: sha256,
		Options: stored, Started: p.tick(),
	})
	if err != nil {
		t.Fatalf("BeginScan gave the error %v", err)
	}
	p.advance(store.StaleAfter + time.Minute)

	_, err = p.scanner(fakeprovider.New(), "0"+sha256[1:]).Resume(t.Context(), scanId, given)
	if !errors.Is(err, app.ErrChanged) {
		t.Fatalf("Resume gave the error %v, want app.ErrChanged", err)
	}
	// The message ends with the command, in backticks.
	message := err.Error()
	start := strings.Index(message, "`disco scan start ")
	if start < 0 || !strings.HasSuffix(message, "`") {
		t.Fatalf("the message %q prints no start command at its end", message)
	}
	command := message[start+1 : len(message)-1]

	want := slices.Concat([]string{
		"disco", "scan", "start", "fake",
		"--sub-account", "123456789012", "--region", "eu-west-1", "--region", "$HOME",
		"--service", "a b\\c", "--resource-type", "red[31mred",
	}, pace, []string{"--=ls", "`x`;y", "--empty", "", "--profile", "it's a $(test)"})
	if got := shellWords(t, command); !slices.Equal(got, want) {
		t.Errorf("sh reads %q as\n%q, want\n%q", command, got, want)
	}
}

// shellWords returns the words that a POSIX shell reads a printed command as: printf
// prints each on a line of its own.
func shellWords(t *testing.T, command string) []string {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), "sh", "-c", `printf '%s\n' `+command).Output() //nolint:gosec // running the command is the test
	if err != nil {
		t.Fatalf("sh could not run %q: %v", command, err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

// TestThePrintedResumeCommand covers "Long scans resume" under "CLI surface" in the
// design: the `disco scan resume` line that a refused resume prints repeats the
// concurrency and the unit time-out that the resume was given, so that the line does
// what was asked for, and so does the `disco scan start` line beside it. The commands
// are not built, so the test runs the lines with printf in their place.
func TestThePrintedResumeCommand(t *testing.T) {
	t.Parallel()

	three, long := 3, 90*time.Second
	resume := regexp.MustCompile("`(disco scan resume [^`]*)`")
	start := regexp.MustCompile("`(disco scan start [^`]*)`")
	for name, test := range map[string]struct {
		// refusing returns a provider whose resume of the scan is refused.
		refusing func(p *played, scanId int64) twisted
		pace     app.Pace
		want     []string

		// starts is true where the refusal prints a start command too.
		starts bool
	}{
		"TheScanRuns": {
			refusing: runsElsewhere,
			pace:     app.Pace{Concurrency: &three, UnitTimeout: &long},
			want:     []string{"--concurrency", "3", "--unit-timeout", "1m30s"},
		},
		"AnotherPrincipal": {
			refusing: signedInAsAnother,
			pace:     app.Pace{Concurrency: &three, UnitTimeout: &long},
			want:     []string{"--concurrency", "3", "--unit-timeout", "1m30s"},
			starts:   true,
		},
		"OnlyAConcurrencyOfZero": {
			refusing: runsElsewhere,
			pace:     app.Pace{Concurrency: new(int)},
			want:     []string{"--concurrency", "0"},
		},
		"OnlyTheUnitTimeout": {
			refusing: runsElsewhere,
			pace:     app.Pace{UnitTimeout: new(time.Duration)},
			want:     []string{"--unit-timeout", "0s"},
		},
		"NoPace": {refusing: signedInAsAnother, starts: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := play(t)
			scanId := p.interrupted()
			_, err := p.scanner(test.refusing(p, scanId), sha256).Resume(t.Context(), scanId, test.pace)
			if err == nil {
				t.Fatal("Resume gave no error, want a refusal")
			}
			found := resume.FindStringSubmatch(err.Error())
			if found == nil {
				t.Fatalf("the message %q prints no resume command", err)
			}
			want := append([]string{"disco", "scan", "resume", strconv.FormatInt(scanId, 10)}, test.want...)
			if got := shellWords(t, found[1]); !slices.Equal(got, want) {
				t.Errorf("sh reads %q as\n%q, want\n%q", found[1], got, want)
			}
			if !test.starts {
				return
			}
			if found = start.FindStringSubmatch(err.Error()); found == nil {
				t.Fatalf("the message %q prints no start command", err)
			}
			want = append([]string{"disco", "scan", "start", "fake"}, test.want...)
			if got := shellWords(t, found[1]); !slices.Equal(got, want) {
				t.Errorf("sh reads %q as\n%q, want\n%q", found[1], got, want)
			}
		})
	}
}

// runsElsewhere returns a provider that has another process resume the scan while the
// session opens.
func runsElsewhere(p *played, scanId int64) twisted {
	return twisted{Provider: fakeprovider.New(), opening: func() {
		if _, err := p.store.ResumeScan(p.t.Context(), scanId, p.tick()); err != nil {
			p.t.Errorf("the other process's ResumeScan gave the error %v", err)
		}
	}}
}

// signedInAsAnother returns a provider whose sessions run under another principal
// than the scan's.
func signedInAsAnother(*played, int64) twisted {
	return twisted{Provider: fakeprovider.New(), principal: "fake:principal/other"}
}
