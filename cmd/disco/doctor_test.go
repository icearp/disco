package main

import (
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// addEmptyPlugin makes the folder of a plugin with no executable in it.
func (i *installed) addEmptyPlugin(key string) {
	i.t.Helper()

	if err := os.Mkdir(filepath.Join(i.data, "disco", "plugins", "disco-"+key), 0o700); err != nil {
		i.t.Fatal(err)
	}
}

// docs/architecture.md, "CLI surface", at The checks of doctor. With no key disco does not
// sign in: the test's plugin fails where it does.
func TestDoctorOfEveryPlugin(t *testing.T) {
	t.Parallel()

	i := install(t)
	run := i.want(0, "doctor")
	if want := "Key   Version  Verified  Source  Runs\nfake  -        no        -       yes\n"; run.stdout != want {
		t.Errorf("printed\n%s\nwant\n%s", run.stdout, want)
	}
	if strings.Contains(run.stderr, "permission") {
		t.Errorf("doctor checked permissions without a key:\n%s", run.stderr)
	}
	i.addEmptyPlugin("empty")
	run = i.want(exitError, "doctor")
	wantMatch(t, "stdout", run.stdout, `(?m)^empty .* no$`)
	wantMatch(t, "stdout", run.stdout, `(?m)^fake .* yes$`)
	run = i.want(exitError, "doctor", "--allow-unverified-plugins=false")
	wantMatch(t, "stdout", run.stdout, `(?m)^fake .* no$`)
}

func TestDoctorNamesWhatIsMissing(t *testing.T) {
	t.Parallel()

	run := install(t).want(exitError, "doctor", "fake", "--profile", profileLacking, "--sub-accounts", "2")
	const want = `Key       fake
Version   -
Verified  no
Source    -
Runs      yes

SubAccountId  Permission    Answer   Reason
123456789012  things:Count  Missing  -
123456789012  things:List   Missing  -
123456789012  things:Read   Unknown  a policy has a condition
111122223333  things:Count  Missing  -
111122223333  things:List   Missing  -
111122223333  things:Read   Unknown  a policy has a condition
`
	if run.stdout != want {
		t.Errorf("printed\n%s\nwant\n%s", run.stdout, want)
	}
	wantMatch(t, "stderr", run.stderr, `(?m)^Permissions of fake:principal/lacking\. Missing: 4\. Could not check: 2\.$`)
	if count := strings.Count(run.stderr, "note: it is a test\n"); count != 1 {
		t.Errorf("the limit is said %d times, want once", count)
	}
}

// A permission that could not be checked does not change the exit code, and is never passed
// over in silence.
func TestDoctorThatCannotBeSure(t *testing.T) {
	t.Parallel()

	run := install(t).want(0, "doctor", "fake", "--profile", profileUnsure)
	wantMatch(t, "stdout", run.stdout, `(?m)^123456789012 +things:Read +Unknown `)
	wantMatch(t, "stderr", run.stderr, `Missing: 0\. Could not check: 1\.`)
	if strings.Contains(run.stderr, "no missing permission") {
		t.Errorf("doctor says that nothing is missing:\n%s", run.stderr)
	}
}

func TestDoctorWithNothingMissing(t *testing.T) {
	t.Parallel()

	run := install(t).want(0, "doctor", "fake", "--profile", profileAllowed)
	if strings.Contains(run.stdout, "Permission") {
		t.Errorf("printed a table of permissions:\n%s", run.stdout)
	}
	wantMatch(t, "stderr", run.stderr, `(?m)^Fake reports no missing permission of fake:principal/allowed\.\nnote: it is a test$`)
}

func TestDoctorAsJSON(t *testing.T) {
	t.Parallel()

	i := install(t)
	type permission struct {
		SubAccountId, Permission, Answer string
		Reason                           *string
	}
	var got struct {
		Key         string
		Runs        bool
		Permissions *struct {
			PrincipalId string
			NotHeld     []permission
			Limits      []string
			NotChecked  []any
		}
	}
	run := i.want(0, "doctor", "fake", "--profile", profileUnsure, "--output", asJSON)
	if err := json.Unmarshal([]byte(run.stdout), &got); err != nil {
		t.Fatalf("read %s: %v", run.stdout, err)
	}
	if got.Key != "fake" || !got.Runs || got.Permissions == nil || got.Permissions.PrincipalId != "fake:principal/unsure" || len(got.Permissions.Limits) != 1 {
		t.Fatalf("printed %s", run.stdout)
	}
	if len(got.Permissions.NotHeld) != 1 || got.Permissions.NotHeld[0].Reason == nil || got.Permissions.NotHeld[0].Answer != "Unknown" {
		t.Errorf("the permissions are %+v, want one unknown with its reason", got.Permissions.NotHeld)
	}
	if len(got.Permissions.NotChecked) != 0 {
		t.Errorf("the Sub Accounts %q were not checked, want none", got.Permissions.NotChecked)
	}
}

// Where the plugin cannot ask, that must not read as nothing missing, and it hides nothing
// that is missing in another Sub Account.
func TestDoctorOfAPluginThatCannotAsk(t *testing.T) {
	t.Parallel()

	i := install(t)
	run := i.want(0, "doctor", "fake", "--output", asJSON)
	wantMatch(t, "stdout", run.stdout, `"NotChecked":\[\{"SubAccountId":"123456789012","Reason":"`)
	wantMatch(t, "stderr", run.stderr, `(?m)^warning: .* 123456789012 .*not be checked`)
	wantMatch(t, "stderr", run.stderr, `because the plugin cannot ask`)
	if strings.Contains(run.stderr, "no missing permission") {
		t.Errorf("doctor says that nothing is missing:\n%s", run.stderr)
	}
}

// What is missing in one Sub Account is shown whatever becomes of the others, and of the
// session's end.
func TestDoctorShowsWhatItFoundBesideAFailure(t *testing.T) {
	t.Parallel()

	i := install(t)
	for _, profile := range []string{profileMixed, profileFailing} {
		run := i.want(exitError, "doctor", "fake", "--profile", profile, "--sub-accounts", "3")
		wantMatch(t, "stdout", run.stdout, `(?m)^123456789012 +things:List +Missing `)
		wantMatch(t, "stderr", run.stderr, `(?m)^warning: .* 111122223333 .*not be checked`)
		wantMatch(t, "stderr", run.stderr, `(?m)^Permissions of .*\. Missing: 1\. Could not check: 0\. Sub Accounts not checked: 2\.$`)
		if failed := strings.Contains(run.stderr, "error: "); failed != (profile == profileFailing) {
			t.Errorf("with the profile %s disco said\n%s", profile, run.stderr)
		}
	}
	run := i.want(exitError, "doctor", "fake", "--profile", profileLate)
	wantMatch(t, "stdout", run.stdout, `(?m)^123456789012 +things:List +Missing `)
	wantMatch(t, "stderr", run.stderr, `(?m)^error: `)
}

// A plugin that ends badly did run, and doctor says the same of it with and without its key.
func TestDoctorOfAPluginThatEndsBadly(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.env = append(i.env, crashVariable+"=1")
	wantMatch(t, "stdout", i.want(exitError, "doctor").stdout, `(?m)^fake .* yes$`)
	wantMatch(t, "stdout", i.want(exitError, "doctor", "fake", "--profile", profileAllowed).stdout, `(?m)^Runs +yes$`)
}

// Text from a plugin or an account cannot move the cursor or change colours.
func TestTheChecksPrintNoControlCharacter(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.env = append(i.env, controlVariable+"=1")
	for code, args := range map[int][][]string{
		0: {
			{"doctor", "fake", "--profile", profileAllowed},
			{"doctor", "fake", "--profile", "\x1b[31m"},
			{"doctor", "fake", "--profile", profileUnsure},
			{"coverage"},
		},
		exitError: {{"doctor", "fake", "--profile", profileRefused}},
	} {
		for _, one := range args {
			if run := i.want(code, one...); strings.Contains(run.stdout+run.stderr, "\x1b") {
				t.Errorf("%q printed %q and %q", one, run.stdout, run.stderr)
			}
		}
	}
	i.want(0, "scan", "start", "fake")
	if run := i.want(0, "coverage"); strings.Contains(run.stdout+run.stderr, "\x1b") {
		t.Errorf("coverage after a scan printed %q and %q", run.stdout, run.stderr)
	}
}

// Where the sign-in fails, the state of the plugin is still shown.
func TestDoctorThatCannotSignIn(t *testing.T) {
	t.Parallel()

	i := install(t)
	for _, profile := range []string{profileRefused, profileUnsupported} {
		run := i.want(exitError, "doctor", "fake", "--profile", profile)
		wantMatch(t, "stdout", run.stdout, `(?m)^Runs +yes$`)
		wantMatch(t, "stderr", run.stderr, `(?m)^error: `)
		if strings.Contains(run.stderr, "missing permission") {
			t.Errorf("doctor speaks of permissions that it did not check:\n%s", run.stderr)
		}
	}
}

func TestDoctorCommandLinesThatAreWrong(t *testing.T) {
	t.Parallel()

	i := install(t)
	for _, args := range [][]string{
		{"missing"},
		{"fake", "other"},
		{"fake", "--profile", "a", "--profile", "b"},
		{"fake", "--unknown", "a"},
		{"--profile", "a"},
		// What a script gives for a variable that is not set.
		{""},
		{"", "fake"},
		{"fake", "--output", asCSV},
	} {
		if run := i.want(exitError, append([]string{"doctor"}, args...)...); run.stdout != "" || !strings.Contains(run.stderr, "error: ") {
			t.Errorf("doctor %q printed %q on stdout, and on stderr\n%s", args, run.stdout, run.stderr)
		}
	}
	run := i.want(exitError, "doctor", "fake", "--allow-unverified-plugins=false")
	wantMatch(t, "stdout", run.stdout, `(?m)^Runs +no$`)
	// Doctor takes the flag once, and a scan can repeat it.
	const repeat = "repeat it"
	if help := i.want(0, "doctor", "fake", "--help").stdout; !strings.Contains(help, "--profile ") || strings.Contains(help, repeat) {
		t.Errorf("the help of doctor is\n%s", help)
	}
	wantMatch(t, "help", i.want(0, "scan", "start", "fake", "--help").stdout, repeat)
}

// docs/architecture.md, "Threat model and release integrity", at Provenance: the line checks
// the executable that is installed.
func TestDoctorSaysHowToCheckTheBuild(t *testing.T) {
	t.Parallel()

	i, key := firstParty(t)
	i.want(0, "install", "fake", "--from", self(t, "1.2.3", key))
	for _, args := range [][]string{{"doctor"}, {"doctor", "fake", "--profile", profileAllowed}} {
		run := i.want(0, args...)
		wantMatch(t, "stdout", run.stdout, `yes`)
		wantMatch(t, "stderr", run.stderr, `(?m)^  gh attestation verify '.*/plugins/disco-fake/disco-fake' --repo icearp/disco-fake$`)
	}
}

// A plugin that scan start refuses does not run.
func TestDoctorOfAPluginWithAClash(t *testing.T) {
	t.Parallel()

	i := install(t)
	env := i.env
	// One flag of every command, one of scan start alone, and the one that cobra adds.
	for _, flag := range []string{"db", "wait", "help"} {
		i.env = append(env, clashVariable+"="+flag) //nolint:gocritic // each run has its own clash
		i.want(exitError, "scan", "start", "fake")
		wantMatch(t, "stdout", i.want(exitError, "doctor").stdout, `(?m)^fake .* no$`)
		wantMatch(t, "stdout", i.want(exitError, "doctor", "fake", "--profile", profileAllowed).stdout, `(?m)^Runs +no$`)
	}
}

// An interrupt counts also where the plugin has answered and is only ending.
func TestAnInterruptWhileThePluginEnds(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"doctor"}, {"doctor", "fake", "--profile", profileAllowed}, {"doctor", "fake", "--profile", profileLacking}, {"coverage"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()

			i := install(t)
			i.env = append(i.env, lingerVariable+"=1")
			begun := i.begin(filepath.Join(i.bin, "disco"), args...)
			i.awaitRunning()
			interrupt(t, begun)
			if run := begun.end(); run.code != exitInterrupted || run.stdout != "" {
				t.Errorf("disco exited with %d and printed %q and\n%s", run.code, run.stdout, run.stderr)
			}
		})
	}
}

// A plugin that was still starting at the interrupt must not read as one that does not run.
func TestDoctorThatIsInterrupted(t *testing.T) {
	t.Parallel()

	i := install(t)
	i.env = append(i.env, muteVariable+"=1")
	doctor := i.begin(filepath.Join(i.bin, "disco"), "doctor")
	started := i.awaitRunning()
	interrupt(t, doctor)
	if run := doctor.end(); run.code != exitInterrupted || run.stdout != "" {
		t.Errorf("disco exited with %d and printed %q and\n%s", run.code, run.stdout, run.stderr)
	}
	wantGone(t, started)
}
