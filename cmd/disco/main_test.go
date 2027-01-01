package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/icearp/disco/internal/app"
	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/plugin"
)

// The test binary is also disco itself and the plugin that disco starts: a test links it
// under the name of each.
const (
	// keyVariable has disco trust a key, in place of those that it embeds.
	keyVariable = "DISCOTEST_KEY"
	// runningVariable names a file that the plugin makes once it is where the test wants
	// it, which is in its second Region for most. It holds the plugin's process ID.
	runningVariable = "DISCOTEST_RUNNING"
	// clashVariable has the plugin add an option with this name, which is that of one of
	// disco's flags.
	clashVariable = "DISCOTEST_CLASH"
	// muteVariable has the plugin make the file and then never answer disco.
	muteVariable = "DISCOTEST_MUTE"
	// crashVariable has the plugin exit with 1 once disco is done with it.
	crashVariable = "DISCOTEST_CRASH"
	// noPolicyVariable has the plugin state no policy.
	noPolicyVariable = "DISCOTEST_NO_POLICY"
	// noCoverageVariable has the plugin state no list of resource types.
	noCoverageVariable = "DISCOTEST_NO_COVERAGE"
	// lingerVariable has the plugin make the file once disco is done with it, and end a
	// second later.
	lingerVariable = "DISCOTEST_LINGER"
	// controlVariable has the plugin put a control character into its texts.
	controlVariable = "DISCOTEST_CONTROL"
	// quotasVariable has the plugin collect three quotas and no resource.
	quotasVariable = "DISCOTEST_QUOTAS"
	// relatedVariable has the plugin collect resources that belong together, as they are at
	// the stage that it names: 1, 2, 3 or renamed.
	relatedVariable = "DISCOTEST_RELATED"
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
	// profileUnsupported opens none either, because the plugin cannot sign in that way.
	profileUnsupported = "unsupported"
)

// What the provider says of the permissions, by the value of --profile. With any other the
// plugin cannot ask.
const (
	profileAllowed = "allowed"
	profileLacking = "lacking"
	profileUnsure  = "unsure"
	// profileMixed lacks a permission in the first Sub Account, and in the others the plugin
	// cannot ask.
	profileMixed = "mixed"
	// profileFailing lacks it there too, and in the others the question fails.
	profileFailing = "failing"
)

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "disco":
		text, given := os.LookupEnv(keyVariable)
		if !given {
			main()
		}
		key, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			panic(err)
		}
		public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P384(), key)
		if err != nil {
			panic(err)
		}
		os.Exit(start(app.Keys{public}, nil))
	case "disco-fake":
		if os.Getenv(muteVariable) != "" {
			if err := tellRunning(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			<-time.After(time.Minute)
		}
		var served plugin.Provider = profiled{fakeprovider.New()}
		if os.Getenv(quotasVariable) != "" {
			served = ofQuotas{fakeprovider.New()}
		}
		if os.Getenv(relatedVariable) != "" {
			served = ofRelated{fakeprovider.New()}
		}
		if err := plugin.Serve(served); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if os.Getenv(lingerVariable) != "" {
			if err := tellRunning(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			<-time.After(time.Second)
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

// ofQuotas is the fake provider with a collector of quotas in place of its own.
type ofQuotas struct{ plugin.Provider }

func (o ofQuotas) Descriptor() plugin.Descriptor {
	descriptor := o.Provider.Descriptor()
	descriptor.Collectors = []plugin.Collector{{CollectorId: "fake.quota", ServiceName: "Fake Quotas", Level: plugin.PerRegion}}
	return descriptor
}

func (o ofQuotas) Open(ctx context.Context, options map[string]string) (plugin.Session, error) {
	session, err := o.Provider.Open(ctx, options)
	return quotaSession{session}, err
}

type quotaSession struct{ plugin.Session }

// Collect yields three quotas. Of the first the provider reports no usage. The others are used
// up to their number, of a limit of ten.
func (quotaSession) Collect(_ context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		for number, usage := range []*float64{nil, new(1.0), new(2.0)} {
			quota := plugin.Quota{
				QuotaId: fmt.Sprintf("q-%d", number), QuotaName: fmt.Sprintf("Things of kind %d", number), ApiService: "fake",
				SubAccountId: unit.SubAccountId, RegionId: unit.RegionId, QuotaLimit: 10, QuotaUsage: usage,
			}
			if !yield(quota, nil) {
				return
			}
		}
		yield(plugin.Complete{}, nil)
	}
}

// The ResourceIds of ofRelated. The part's is a derived ID, which a shell reads as two
// commands where it is not quoted.
const (
	netId     = "fake:123456789012:net/1"
	machineId = "fake:123456789012:machine/1"
	renamedId = "fake:123456789012:machine/renamed"
	partId    = "disco:Fake::Part;Name=it's@" + netId
)

// ofRelated is the fake provider with a collector of a net, of a machine and a part that
// belong to it, and of twins that share a unique ID, in place of its own.
type ofRelated struct{ plugin.Provider }

func (o ofRelated) Descriptor() plugin.Descriptor {
	descriptor := o.Provider.Descriptor()
	descriptor.Collectors = []plugin.Collector{{
		CollectorId: "fake.related", ServiceName: "Fake Nets", Level: plugin.PerRegion, Fields: []string{"Size", "Net", "Text"},
		ResourceTypes: []string{"Fake::Net", "Fake::Machine", "Fake::Part", "Fake::Twin"},
		Replacement:   map[string]string{"Fake::Machine": "UniqueId"},
	}}
	return descriptor
}

func (o ofRelated) Open(ctx context.Context, options map[string]string) (plugin.Session, error) {
	session, err := o.Provider.Open(ctx, options)
	return relatedSession{session}, err
}

type relatedSession struct{ plugin.Session }

// Collect yields every resource at stage 1. At stage 2 the machine has other content, and
// the part is gone. At stage 3 the machine is gone too, and at stage renamed it has another
// ResourceId.
func (relatedSession) Collect(_ context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	stage := os.Getenv(relatedVariable)
	records := []plugin.Resource{
		{ResourceId: netId, ResourceType: "Fake::Net", ResourceName: "net\x1b[31m", UniqueId: "net-1", Properties: jsontext.Value(`{"Text":"\u001b[31m\u009b"}`)},
		{ResourceId: "fake:1:twin", ResourceType: "Fake::Twin", UniqueId: "twin", Properties: jsontext.Value(`{}`)},
		{ResourceId: "fake:2:twin", ResourceType: "Fake::Twin", UniqueId: "twin", Properties: jsontext.Value(`{}`)},
	}
	machine := plugin.Resource{
		ResourceId: machineId, ResourceType: "Fake::Machine", ResourceName: "web", UniqueId: "m-1", Tags: map[string]string{"env": "dev", "none": ""},
		Properties:    jsontext.Value(`{"Net":"net-1","Size":1}`),
		Relationships: []plugin.Relationship{{PropertyPath: "Net", RelationshipType: "References", TargetResourceId: netId}},
	}
	switch stage {
	case "1":
		part := plugin.Resource{ResourceId: partId, ResourceType: "Fake::Part", ParentResourceId: netId, Properties: jsontext.Value(`{}`)}
		records = append(records, machine, part)
	case "2":
		machine.Tags = map[string]string{"env": "\x1b[31mprod", "none": ""}
		machine.Properties = jsontext.Value(`{"Size":2,"Text":"` + strings.Repeat("é", 100) + `"}`)
		machine.Relationships, machine.Unread = nil, []plugin.Unread{{Operation: "GetNet", Code: "AccessDenied"}}
		records = append(records, machine)
	case "renamed":
		machine.ResourceId = renamedId
		records = append(records, machine)
	}
	return func(yield func(plugin.Record, error) bool) {
		for _, record := range records {
			record.SubAccountId, record.RegionId = unit.SubAccountId, unit.RegionId
			if !yield(record, nil) {
				return
			}
		}
		yield(plugin.Complete{}, nil)
	}
}

// profiled is the fake provider with the option --profile, which selects an identity.
type profiled struct{ plugin.Provider }

func (p profiled) Descriptor() plugin.Descriptor {
	descriptor := p.Provider.Descriptor()
	descriptor.Options = append(descriptor.Options, plugin.Option{Name: "profile", Help: "the profile to sign in with", Identity: true})
	if name := os.Getenv(clashVariable); name != "" {
		descriptor.Options = append(descriptor.Options, plugin.Option{Name: name, Help: "an option of the plugin's"})
	}
	if os.Getenv(noPolicyVariable) == "" {
		descriptor.Policies = []string{"{\n  \"Allow\": \"one\"\n}", `{"Allow": "two"}`}
	}
	if os.Getenv(noCoverageVariable) == "" {
		descriptor.Coverage = &plugin.Coverage{
			List:    "the list of a test",
			Types:   []string{"Other::One", "Other::Two", "Other::Three", "Fake::Thing", "Fake::Part", "Fake::Gap", "Fake::Unsaid"},
			FoundIn: map[string]string{"Fake::Part": fakeprovider.ThingType},
			Gaps:    map[string]string{"Fake::Gap": "nothing lists it"},
			Hints:   1234, LeftOut: []string{"fake:GetPassword", "fake:MintToken"},
		}
	}
	if os.Getenv(controlVariable) != "" {
		descriptor.ServiceProviderName += "\x1b[31m"
		descriptor.Coverage.List += "\x1b[31m"
	}
	return descriptor
}

func (p profiled) Open(ctx context.Context, options map[string]string) (plugin.Session, error) {
	if options["profile"] == profileRefused {
		return nil, plugin.ErrAccessDenied
	}
	if options["profile"] == profileUnsupported {
		return nil, plugin.ErrUnsupported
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

func (s profiledSession) CheckPermissions(ctx context.Context, of plugin.SubAccount) (plugin.PermissionCheck, error) {
	check := plugin.PermissionCheck{Limits: []string{"it is a test"}}
	if os.Getenv(controlVariable) != "" {
		check.Limits[0] += "\x1b[31m"
	}
	isFirst := of.SubAccountId == fakeprovider.SubAccountId
	switch s.profile {
	case profileMixed:
		if !isFirst {
			return s.Session.CheckPermissions(ctx, of)
		}
		check.Missing = []string{"things:List"}
	case profileFailing:
		if !isFirst {
			return plugin.PermissionCheck{}, plugin.ErrAccessDenied
		}
		check.Missing = []string{"things:List"}
	case profileLate:
		check.Missing = []string{"things:List"}
	case profileAllowed:
	case profileLacking:
		check.Missing = []string{"things:List", "things:Count"}
		check.Unknown = map[string]string{"things:Read": "a policy has a condition"}
	case profileUnsure:
		check.Unknown = map[string]string{"things:Read": "a policy has a condition"}
	default:
		return s.Session.CheckPermissions(ctx, of)
	}
	return check, nil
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

// TestNoCommandRunsWithoutKeys covers a build whose embedded keys cannot be read.
func TestNoCommandRunsWithoutKeys(t *testing.T) {
	t.Parallel()

	if code := start(nil, errors.New("no key")); code != exitError {
		t.Errorf("start gave the exit code %d, want %d", code, exitError)
	}
}
