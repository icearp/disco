package main

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/plugin"
)

// The test binary is also disco itself and the plugin that disco starts: a test links it
// under the name of each.
const (
	// runningVariable names a file that the plugin makes once it is where the test wants
	// it, which is in its second Region for most. It holds the plugin's process ID.
	runningVariable = "DISCOTEST_RUNNING"
	// clashVariable has the plugin add an option with the name of one of disco's flags.
	clashVariable = "DISCOTEST_CLASH"
	// muteVariable has the plugin make the file and then never answer disco.
	muteVariable = "DISCOTEST_MUTE"
	// crashVariable has the plugin exit with 1 once disco is done with it.
	crashVariable = "DISCOTEST_CRASH"
	// noPolicyVariable has the plugin state no policy.
	noPolicyVariable = "DISCOTEST_NO_POLICY"
)

// What a scan meets in the second Region, by the value of --profile.
const (
	profileDenied  = "denied"
	profileExpired = "expired"
	// profileSlow waits there until it is cancelled, and profileStuck for ever.
	profileSlow  = "slow"
	profileStuck = "stuck"
	// profileLarge is slow, and its records there are large: 50 kB each.
	profileLarge = "large"
	// profileLate is slow, and its credentials have expired when the session closes.
	profileLate = "late"
	// profileRefused opens no session.
	profileRefused = "refused"
)

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "disco":
		main()
	case "disco-fake":
		if os.Getenv(muteVariable) != "" {
			if err := tellRunning(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			<-time.After(time.Minute)
		}
		if err := plugin.Serve(profiled{fakeprovider.New()}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if os.Getenv(crashVariable) != "" {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// tellRunning makes the file that runningVariable names.
func tellRunning() error {
	return os.WriteFile(os.Getenv(runningVariable), []byte(strconv.Itoa(os.Getpid())), 0o600) //nolint:gosec // the test names the file
}

// profiled is the fake provider with the option --profile, which selects an identity.
type profiled struct{ plugin.Provider }

func (p profiled) Descriptor() plugin.Descriptor {
	descriptor := p.Provider.Descriptor()
	descriptor.Options = append(descriptor.Options, plugin.Option{Name: "profile", Help: "the profile to sign in with", Identity: true})
	if os.Getenv(clashVariable) != "" {
		descriptor.Options = append(descriptor.Options, plugin.Option{Name: "db", Help: "a database of the plugin's"})
	}
	if os.Getenv(noPolicyVariable) == "" {
		descriptor.Policies = []string{"{\n  \"Allow\": \"one\"\n}", `{"Allow": "two"}`}
	}
	return descriptor
}

func (p profiled) Open(ctx context.Context, options map[string]string) (plugin.Session, error) {
	if options["profile"] == profileRefused {
		return nil, plugin.ErrAccessDenied
	}
	session, err := p.Provider.Open(ctx, options)
	if err != nil {
		return nil, err
	}
	return profiledSession{session, options["profile"]}, nil
}

type profiledSession struct {
	plugin.Session

	profile string
}

func (s profiledSession) Identity() plugin.Identity {
	return plugin.Identity{PrincipalId: "fake:principal/" + s.profile, SubAccountId: fakeprovider.SubAccountId}
}

func (s profiledSession) Close() error {
	if s.profile == profileLate {
		return plugin.ErrCredentialsExpired
	}
	return s.Session.Close()
}

func (s profiledSession) Collect(ctx context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	if unit.RegionId != "fake-region-2" {
		return s.Session.Collect(ctx, unit)
	}
	return func(yield func(plugin.Record, error) bool) {
		switch s.profile {
		case profileDenied:
			yield(nil, plugin.ErrAccessDenied)
			return
		case profileExpired:
			yield(nil, plugin.ErrCredentialsExpired)
			return
		case profileSlow, profileStuck, profileLate, profileLarge:
			for record, err := range s.Session.Collect(ctx, unit) {
				if _, claim := record.(plugin.Complete); claim {
					break
				}
				if resource, ok := record.(plugin.Resource); ok && s.profile == profileLarge {
					resource.Properties = jsontext.Value(`{"Text":"` + strings.Repeat("large ", 50_000/6) + `"}`)
					record = resource
				}
				if !yield(record, err) {
					return
				}
			}
			if err := tellRunning(); err != nil {
				yield(nil, err)
				return
			}
			if s.profile == profileStuck {
				<-time.After(time.Minute)
			}
			<-ctx.Done()
			yield(nil, context.Cause(ctx))
			return
		}
		for record, err := range s.Session.Collect(ctx, unit) {
			if !yield(record, err) {
				return
			}
		}
	}
}
