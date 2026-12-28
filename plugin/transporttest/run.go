// Package transporttest holds the conformance suite that every transport of the plugin
// contract passes. The rules it checks are in docs/architecture.md of the core's
// repository, under "Provider contract" and "Transports".
package transporttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/icearp/disco/plugin"
)

// Connect puts the transport under test between a provider and the core. It returns the
// provider as the core sees it, and a function that hangs up from the core's side and
// returns when the serving side has stopped, with the serving side's error.
//
// The backpressure check runs inside testing/synctest, which waits until every goroutine
// is blocked on something inside the program. So the two sides must be joined in memory,
// by channels or an io.Pipe: with a pipe of the operating system or a socket between
// them that check never ends.
type Connect func(t *testing.T, served plugin.Provider) (core plugin.Provider, hangUp func() error)

// patience is how long a check waits for something that must happen. A healthy
// transport answers at once, so the time is only reached when the check fails.
const patience = 30 * time.Second

// Run runs the suite against one transport.
func Run(t *testing.T, connect Connect) {
	t.Helper()

	checks := []struct {
		name  string
		check func(*testing.T, Connect)
	}{
		{"the descriptor and the opening of a session", checkDescriptorAndOpen},
		{"what a session lists", checkSessionAnswers},
		{"the check of the permissions", checkPermissionCheck},
		{"errors of a request with one answer", checkAnswerErrors},
		{"records arrive in order", checkOrder},
		{"eight streams at once", checkConcurrentStreams},
		{"a stream without the complete claim", checkNoClaim},
		{"a record after the complete claim", checkRecordAfterClaim},
		{"an error after the complete claim", checkErrorAfterClaim},
		{"a record of a type the contract does not have", checkUnknownRecordType},
		{"nothing follows the complete claim", checkNothingAfterClaim},
		{"a nil record", checkNilRecord},
		{"records yielded as pointers", checkPointerRecords},
		{"the core's records are copies", checkRecordsAreCopies},
		{"error codes", checkErrorCodes},
		{"cancelling ends the stream at once", checkCancel},
		{"a record that is ready when the core cancels", checkCancelWithRecordReady},
		{"leaving the stream early cancels it", checkLeaveEarly},
		{"leaving the stream early stops a provider that ignores its context", checkLeaveEarlyIgnored},
		{"the plugin blocks when the core stops reading", checkBackpressure},
		{"the cap on a record's size", checkRecordCap},
		{"hanging up ends the serving side", checkHangUp},
		{"hanging up while the core is not reading", checkHangUpWhileNotReading},
		{"hanging up while the provider is blocked in a yield", checkHangUpWhileYielding},
		{"calls after a hang-up", checkCallsAfterHangUp},
	}
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.check(t, connect)
		})
	}
}

// provider is a plugin.Provider made of functions, so that each check scripts its own.
type provider struct {
	descriptor plugin.Descriptor
	open       func(ctx context.Context, opts map[string]string) (plugin.Session, error)
}

func (p provider) Descriptor() plugin.Descriptor { return p.descriptor }

func (p provider) Open(ctx context.Context, opts map[string]string) (plugin.Session, error) {
	return p.open(ctx, opts)
}

// session is a plugin.Session made of functions. A check sets the ones it calls.
type session struct {
	identity    plugin.Identity
	partitions  func(context.Context) ([]plugin.Partition, error)
	subAccounts func(context.Context, plugin.Partition) ([]plugin.SubAccount, error)
	regions     func(context.Context, plugin.SubAccount) ([]plugin.Region, error)
	permissions func(context.Context, plugin.SubAccount) (plugin.PermissionCheck, error)
	collect     func(context.Context, plugin.Unit) iter.Seq2[plugin.Record, error]
	closed      func() error
}

func (s session) Identity() plugin.Identity { return s.identity }

func (s session) Partitions(ctx context.Context) ([]plugin.Partition, error) {
	return s.partitions(ctx)
}

func (s session) SubAccounts(ctx context.Context, p plugin.Partition) ([]plugin.SubAccount, error) {
	return s.subAccounts(ctx, p)
}

func (s session) Regions(ctx context.Context, a plugin.SubAccount) ([]plugin.Region, error) {
	return s.regions(ctx, a)
}

func (s session) CheckPermissions(ctx context.Context, a plugin.SubAccount) (plugin.PermissionCheck, error) {
	return s.permissions(ctx, a)
}

func (s session) Collect(ctx context.Context, u plugin.Unit) iter.Seq2[plugin.Record, error] {
	return s.collect(ctx, u)
}

func (s session) Close() error {
	if s.closed == nil {
		return nil
	}
	return s.closed()
}

// open connects a provider that serves one session, opens it from the core's side, and
// hangs up when the test ends.
func open(t *testing.T, connect Connect, served session) plugin.Session {
	t.Helper()

	core, _ := connectOnce(t, connect, provider{
		open: func(context.Context, map[string]string) (plugin.Session, error) { return served, nil },
	})
	opened, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}
	return opened
}

// connectOnce connects a provider and returns a hang-up that is safe to call twice: the
// test may call it, and the end of the test calls it too.
func connectOnce(t *testing.T, connect Connect, served plugin.Provider) (plugin.Provider, func() error) {
	t.Helper()

	core, hangUp := connect(t, served)
	once := sync.OnceValue(hangUp)
	t.Cleanup(func() {
		if err := once(); err != nil {
			t.Errorf("hang up: %v", err)
		}
	})
	return core, once
}

// collecting returns a session whose every unit yields what the function yields.
func collecting(yield func(ctx context.Context, u plugin.Unit, yield func(plugin.Record, error) bool)) session {
	return session{
		collect: func(ctx context.Context, u plugin.Unit) iter.Seq2[plugin.Record, error] {
			return func(next func(plugin.Record, error) bool) { yield(ctx, u, next) }
		},
	}
}

// drain reads a stream to its end. It returns the records in order and the error that
// ended the stream, if one did.
func drain(stream iter.Seq2[plugin.Record, error]) ([]plugin.Record, error) {
	var records []plugin.Record
	for record, err := range stream {
		if err != nil {
			return records, err
		}
		records = append(records, record)
	}
	return records, nil
}

// streamResult is what a stream gave before it ended, and the error that ended it.
type streamResult struct {
	records []plugin.Record
	err     error
}

// reading drains a stream on a goroutine of its own, and calls each after every record
// with the number read so far. The result arrives on the returned channel, and the
// caller waits for it there.
func reading(stream iter.Seq2[plugin.Record, error], each func(read int)) <-chan streamResult {
	results := make(chan streamResult, 1)
	go func() {
		var got streamResult
		for record, err := range stream {
			if err != nil {
				got.err = err
				break
			}
			got.records = append(got.records, record)
			each(len(got.records))
		}
		results <- got
	}()
	return results
}

// hangUpWithin hangs up, and fails the test when that does not return. The hang-up runs
// on a goroutine of its own, so that a transport that cannot stop its provider fails the
// check and does not stall it.
func hangUpWithin(t *testing.T, hangUp func() error) error {
	t.Helper()

	stopped := make(chan error, 1)
	go func() { stopped <- hangUp() }()
	return awaitValue(t, stopped, "the hang-up returned")
}

// awaitValue waits for a value that must come.
func awaitValue[T any](t *testing.T, values <-chan T, what string) T {
	t.Helper()

	select {
	case value := <-values:
		return value
	case <-time.After(patience):
		t.Fatalf("waited %s and did not see: %s", patience, what)
		panic("unreachable")
	}
}

// await waits for a signal that must come.
func await(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-signal:
	case <-time.After(patience):
		t.Fatalf("waited %s and did not see: %s", patience, what)
	}
}

// resource returns a small resource record with a made-up ID.
func resource(id string) plugin.Resource {
	return plugin.Resource{
		ResourceId:   id,
		ResourceType: "AWS::EC2::Instance",
		Properties:   json.RawMessage(`{"InstanceType":"m5.large"}`),
	}
}

func wantRecords(t *testing.T, got, want []plugin.Record) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("got %d records, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("record %d\n got %#v\nwant %#v", i, got[i], want[i])
		}
	}
}

// checkDescriptorAndOpen covers the descriptor and the opening of a session: the
// provider's descriptor and identity reach the core whole, and the core's options reach
// the provider.
func checkDescriptorAndOpen(t *testing.T, connect Connect) {
	t.Helper()

	descriptor := plugin.Descriptor{
		Key:                 "fake",
		ServiceProviderName: "Fake Cloud",
		ContractVersion:     "1.0",
		Options:             []plugin.Option{{Name: "profile", Help: "the profile to scan with", Identity: true}},
		Collectors: []plugin.Collector{{
			CollectorId:   "fake.compute.instance",
			ApiService:    "compute",
			ServiceName:   "Fake Compute",
			ResourceTypes: []string{"Fake::Compute::Instance"},
			Replacement:   map[string]string{"Fake::Compute::Instance": "UniqueId"},
			Level:         plugin.PerRegion,
			Permissions:   []string{"compute:ListInstances"},
			RunsAfter:     []string{"fake.compute.network", "fake.compute.disk"},
			Parents:       []string{"fake.compute.network"},
			Fields:        []string{"InstanceType", "Tags[*]"},
			Volatile:      []string{"LastSeen"},
			SecretPaths:   []string{"UserData"},
			Ordered:       []string{"Commands"},
			References:    []string{"NetworkId"},
			SchemaHash:    "0123abcd",
		}},
		Transports: []string{"jsonl"},
		Policies:   []string{`{"Allow":["compute:ListInstances"]}`, `{"Allow":["compute:ListRegions"]}`},
		Coverage: &plugin.Coverage{
			List:    "Fake Cloud resource types, 2026-12-01",
			Types:   []string{"Fake::Compute::Address", "Fake::Compute::Instance", "Fake::Compute::Lease"},
			FoundIn: map[string]string{"Fake::Compute::Address": "Fake::Compute::Instance"},
			Gaps:    map[string]string{"Fake::Compute::Lease": "no call lists it"},
			Hints:   3,
			LeftOut: []string{"compute:GetPassword"},
		},
	}
	identity := plugin.Identity{
		PrincipalId:  "arn:aws:iam::123456789012:role/audit",
		SubAccountId: "123456789012",
		Attributes:   map[string]string{"tenant": "example"},
	}

	var gotOptions map[string]string
	core, _ := connectOnce(t, connect, provider{
		descriptor: descriptor,
		open: func(_ context.Context, opts map[string]string) (plugin.Session, error) {
			gotOptions = opts
			return session{identity: identity}, nil
		},
	})

	wantEqual(t, "the descriptor", core.Descriptor(), descriptor)
	opened, err := core.Open(t.Context(), map[string]string{"profile": "prod"})
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}
	wantEqual(t, "the options the provider was opened with", gotOptions, map[string]string{"profile": "prod"})
	wantEqual(t, "the identity", opened.Identity(), identity)
}

// checkSessionAnswers covers what a session lists, and its closing: each answer reaches
// the core whole, and what the core asks about reaches the provider whole.
func checkSessionAnswers(t *testing.T, connect Connect) {
	t.Helper()

	partition := plugin.Partition{PartitionId: "aws", PartitionName: "AWS Standard"}
	subAccount := plugin.SubAccount{
		SubAccountId:   "123456789012",
		SubAccountName: "prod",
		SubAccountType: "member",
		PartitionId:    "aws",
		BillingAccount: plugin.BillingAccount{
			BillingAccountId:   "111122223333",
			BillingAccountName: "payer",
			BillingAccountType: "management",
		},
	}
	region := plugin.Region{
		RegionId:          "us-east-1",
		RegionName:        "US East",
		AvailabilityZones: []string{"us-east-1a", "us-east-1b"},
	}

	var gotPartition plugin.Partition
	var gotSubAccount plugin.SubAccount
	closed := false
	opened := open(t, connect, session{
		partitions: func(context.Context) ([]plugin.Partition, error) { return []plugin.Partition{partition}, nil },
		subAccounts: func(_ context.Context, p plugin.Partition) ([]plugin.SubAccount, error) {
			gotPartition = p
			return []plugin.SubAccount{subAccount}, nil
		},
		regions: func(_ context.Context, a plugin.SubAccount) ([]plugin.Region, error) {
			gotSubAccount = a
			return []plugin.Region{region}, nil
		},
		closed: func() error { closed = true; return nil },
	})

	partitions, err := opened.Partitions(t.Context())
	wantAnswer(t, "the partitions", partitions, err, []plugin.Partition{partition})
	subAccounts, err := opened.SubAccounts(t.Context(), partition)
	wantAnswer(t, "the Sub Accounts", subAccounts, err, []plugin.SubAccount{subAccount})
	wantEqual(t, "the partition the provider was asked about", gotPartition, partition)
	regions, err := opened.Regions(t.Context(), subAccount)
	wantAnswer(t, "the Regions", regions, err, []plugin.Region{region})
	wantEqual(t, "the Sub Account the provider was asked about", gotSubAccount, subAccount)

	if err := opened.Close(); err != nil {
		t.Errorf("close the session: %v", err)
	}
	if !closed {
		t.Error("closing the session did not reach the provider's session")
	}
}

// checkPermissionCheck covers what the provider says about the permissions in one Sub
// Account: it reaches the core whole, and the Sub Account reaches the provider whole.
func checkPermissionCheck(t *testing.T, connect Connect) {
	t.Helper()

	want := plugin.PermissionCheck{
		Missing: []string{"compute:ListInstances"},
		Unknown: map[string]string{"compute:ListRegions": "a policy has a condition"},
		Limits:  []string{"policies on a resource are not looked at"},
	}
	subAccount := plugin.SubAccount{SubAccountId: "123456789012", PartitionId: "aws"}
	var asked plugin.SubAccount
	opened := open(t, connect, session{
		permissions: func(_ context.Context, a plugin.SubAccount) (plugin.PermissionCheck, error) {
			asked = a
			return want, nil
		},
	})

	got, err := opened.CheckPermissions(t.Context(), subAccount)
	wantAnswer(t, "the check of the permissions", got, err, want)
	wantEqual(t, "the Sub Account the provider was asked about", asked, subAccount)
}

func wantEqual(t *testing.T, what string, got, want any) {
	t.Helper()

	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s\n got %#v\nwant %#v", what, got, want)
	}
}

func wantAnswer(t *testing.T, what string, got any, err error, want any) {
	t.Helper()

	if err != nil {
		t.Errorf("%s: %v", what, err)
		return
	}
	wantEqual(t, what, got, want)
}

// checkAnswerErrors covers a request with one answer that fails. An error of the closed
// set reaches the core as that error, also when the provider wrapped it. Any other error
// reaches the core with the code Internal, and the provider's own error value does not
// cross the transport.
func checkAnswerErrors(t *testing.T, connect Connect) {
	t.Helper()

	unknown := errors.New("made-up fault")
	failures := map[string]error{
		"closed set": fmt.Errorf("sign in: %w", plugin.ErrCredentialsExpired),
		"unknown":    unknown,
	}
	core, _ := connectOnce(t, connect, provider{
		open: func(_ context.Context, opts map[string]string) (plugin.Session, error) {
			if failure, fails := failures[opts["open fails"]]; fails {
				return nil, failure
			}
			failure := failures[opts["calls fail"]]
			return session{
				partitions:  func(context.Context) ([]plugin.Partition, error) { return nil, failure },
				subAccounts: func(context.Context, plugin.Partition) ([]plugin.SubAccount, error) { return nil, failure },
				regions:     func(context.Context, plugin.SubAccount) ([]plugin.Region, error) { return nil, failure },
				permissions: func(context.Context, plugin.SubAccount) (plugin.PermissionCheck, error) {
					return plugin.PermissionCheck{Missing: []string{"compute:ListInstances"}}, failure
				},
				closed: func() error { return failure },
			}, nil
		},
	})

	for kind := range failures {
		want := func(call string, err error) {
			if kind == "closed set" && !errors.Is(err, plugin.ErrCredentialsExpired) {
				t.Errorf("%s gave %v, want ErrCredentialsExpired", call, err)
			}
			if kind == "unknown" && (plugin.ErrorCode(err) != "Internal" || errors.Is(err, unknown)) {
				t.Errorf("%s gave %v, want an error of code Internal that is not the provider's own value", call, err)
			}
		}

		_, err := core.Open(t.Context(), map[string]string{"open fails": kind})
		want("Open", err)
		opened, err := core.Open(t.Context(), map[string]string{"calls fail": kind})
		if err != nil {
			t.Fatalf("open the session: %v", err)
		}
		_, err = opened.Partitions(t.Context())
		want("Partitions", err)
		_, err = opened.SubAccounts(t.Context(), plugin.Partition{})
		want("SubAccounts", err)
		_, err = opened.Regions(t.Context(), plugin.SubAccount{})
		want("Regions", err)
		check, err := opened.CheckPermissions(t.Context(), plugin.SubAccount{})
		want("CheckPermissions", err)
		wantEqual(t, "the check that came with an error", check, plugin.PermissionCheck{})
		want("Close", opened.Close())
	}
}

// checkOrder covers "Records arrive in order", with a resource and a quota that fill
// every field.
func checkOrder(t *testing.T, connect Connect) {
	t.Helper()

	usage := 3.5
	want := []plugin.Record{
		plugin.Resource{
			ResourceId:       "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc",
			ResourceName:     "web-1",
			ResourceType:     "AWS::EC2::Instance",
			SubAccountId:     "123456789012",
			RegionId:         "us-east-1",
			AvailabilityZone: "us-east-1a",
			Tags:             map[string]string{"env": "prod"},
			CreatedTime:      "2026-12-01T06:00:04Z",
			UniqueId:         "i-0abc",
			ParentResourceId: "arn:aws:ec2:us-east-1:123456789012:vpc/vpc-0abc",
			ManagedBy:        "OtherAccount",
			OwnerAccountId:   "111122223333",
			OwnerAccountName: "Example Vendor",
			KeepIfReferenced: true,
			Properties:       json.RawMessage(`{"InstanceType":"m5.large","Big":18446744073709551615}`),
			Relationships: []plugin.Relationship{{
				RelationshipType: "References",
				PropertyPath:     "SecurityGroups[*].GroupId",
				TargetResourceId: "arn:aws:ec2:us-east-1:123456789012:security-group/sg-0123",
			}},
			Unread: []plugin.Unread{{Operation: "GetBucketPolicy", Code: "AccessDenied"}},
		},
		plugin.Quota{
			QuotaId:      "L-1216C47A",
			QuotaName:    "Running instances",
			ApiService:   "ec2",
			SubAccountId: "123456789012",
			RegionId:     "us-east-1",
			QuotaLimit:   5,
			QuotaUsage:   &usage,
			QuotaUnit:    "None",
			Adjustable:   true,
		},
	}
	for i := range 500 {
		want = append(want, resource(fmt.Sprintf("r-%03d", i)))
	}
	want = append(want, plugin.Complete{})

	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		for _, record := range want {
			if !yield(record, nil) {
				return
			}
		}
	}))

	got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}))
	if err != nil {
		t.Fatalf("the stream ended with %v", err)
	}
	wantRecords(t, got, want)
}

// checkConcurrentStreams covers "Requests are multiplexed": eight streams are open at
// the same moment, and each gets its own records in order.
func checkConcurrentStreams(t *testing.T, connect Connect) {
	t.Helper()

	const streams, perStream = 8, 300
	var started atomic.Int32
	allStarted := make(chan struct{})
	opened := open(t, connect, collecting(func(ctx context.Context, u plugin.Unit, yield func(plugin.Record, error) bool) {
		if started.Add(1) == streams {
			close(allStarted)
		}
		select {
		case <-allStarted:
		case <-ctx.Done():
			yield(nil, ctx.Err())
			return
		}
		for i := range perStream {
			if !yield(resource(fmt.Sprintf("%s/%03d", u.CollectorId, i)), nil) {
				return
			}
		}
		yield(plugin.Complete{}, nil)
	}))

	results := make([]<-chan streamResult, streams)
	for stream := range streams {
		unit := plugin.Unit{CollectorId: fmt.Sprintf("c%d", stream)}
		results[stream] = reading(opened.Collect(t.Context(), unit), func(int) {})
	}
	for stream, result := range results {
		got := awaitValue(t, result, fmt.Sprintf("the end of stream %d", stream))
		if got.err != nil {
			t.Fatalf("stream %d ended with %v", stream, got.err)
		}
		want := make([]plugin.Record, 0, perStream+1)
		for i := range perStream {
			want = append(want, resource(fmt.Sprintf("c%d/%03d", stream, i)))
		}
		wantRecords(t, got.records, append(want, plugin.Complete{}))
	}
}

// checkNoClaim covers a stream that ends without the complete claim and without an
// error: the core sees the records and no claim.
func checkNoClaim(t *testing.T, connect Connect) {
	t.Helper()

	want := []plugin.Record{resource("r-1"), resource("r-2"), resource("r-3")}
	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		for _, record := range want {
			if !yield(record, nil) {
				return
			}
		}
	}))

	got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}))
	if err != nil {
		t.Fatalf("the stream ended with %v", err)
	}
	wantRecords(t, got, want)
}

// checkRecordAfterClaim covers a provider that yields a record after its complete claim.
// The claim says the listing was whole, so a claim that something follows is broken: the
// core must see an error and no claim.
func checkRecordAfterClaim(t *testing.T, connect Connect) {
	t.Helper()

	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		_ = yield(resource("r-1"), nil) && yield(plugin.Complete{}, nil) && yield(resource("r-2"), nil)
	}))

	got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}))
	if plugin.ErrorCode(err) != "Internal" {
		t.Errorf("the stream ended with %v, want an error of code Internal", err)
	}
	for _, record := range got {
		if _, isClaim := record.(plugin.Complete); isClaim {
			t.Error("the core saw the complete claim of a stream that went on after it")
		}
	}
}

// checkErrorAfterClaim covers a provider that yields an error after its complete claim:
// the stream ends with that error, and the claim does not reach the core.
func checkErrorAfterClaim(t *testing.T, connect Connect) {
	t.Helper()

	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		_ = yield(resource("r-1"), nil) && yield(plugin.Complete{}, nil) && yield(nil, plugin.ErrThrottled)
	}))

	got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}))
	if !errors.Is(err, plugin.ErrThrottled) {
		t.Errorf("the stream ended with %v, want ErrThrottled", err)
	}
	wantRecords(t, got, []plugin.Record{resource("r-1")})
}

// embedded satisfies plugin.Record through the resource it embeds, and is none of the
// contract's records.
type embedded struct{ plugin.Resource }

// checkUnknownRecordType covers a provider that yields a record of a type of its own:
// the stream ends with an error of code Internal, and without the complete claim.
func checkUnknownRecordType(t *testing.T, connect Connect) {
	t.Helper()

	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		_ = yield(resource("r-1"), nil) && yield(embedded{resource("r-2")}, nil) && yield(plugin.Complete{}, nil)
	}))

	got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}))
	if plugin.ErrorCode(err) != "Internal" {
		t.Errorf("the stream ended with %v, want an error of code Internal", err)
	}
	wantRecords(t, got, []plugin.Record{resource("r-1")})
}

// checkNothingAfterClaim covers "A stream ends once": a core that cancels when it gets
// the complete claim, and goes on reading, gets nothing more.
func checkNothingAfterClaim(t *testing.T, connect Connect) {
	t.Helper()

	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		_ = yield(resource("r-1"), nil) && yield(plugin.Complete{}, nil)
	}))

	for range 200 {
		ctx, cancel := context.WithCancel(t.Context())
		claimed := false
		for record, err := range opened.Collect(ctx, plugin.Unit{CollectorId: "c"}) {
			if claimed {
				t.Fatalf("after the complete claim the stream gave %#v, %v", record, err)
			}
			if _, isClaim := record.(plugin.Complete); isClaim {
				claimed = true
				cancel()
			}
		}
		cancel()
		if !claimed {
			t.Fatal("the stream ended without the complete claim")
		}
	}
}

// checkNilRecord covers a provider that yields no record and no error: the stream ends
// with an error of code Internal, and without the complete claim.
func checkNilRecord(t *testing.T, connect Connect) {
	t.Helper()

	opened := open(t, connect, collecting(func(_ context.Context, u plugin.Unit, yield func(plugin.Record, error) bool) {
		nils := map[string]plugin.Record{
			"nil":          nil,
			"nil resource": (*plugin.Resource)(nil),
			"nil quota":    (*plugin.Quota)(nil),
			"nil claim":    (*plugin.Complete)(nil),
		}
		_ = yield(resource("r-1"), nil) && yield(nils[u.CollectorId], nil) && yield(plugin.Complete{}, nil)
	}))

	for _, kind := range []string{"nil", "nil resource", "nil quota", "nil claim"} {
		got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: kind}))
		if plugin.ErrorCode(err) != "Internal" {
			t.Errorf("a stream with a %s record ended with %v, want an error of code Internal", kind, err)
		}
		wantRecords(t, got, []plugin.Record{resource("r-1")})
	}
}

// checkPointerRecords covers a provider that yields pointers to its records. A pointer
// satisfies plugin.Record as a value does, and the core gets values either way.
func checkPointerRecords(t *testing.T, connect Connect) {
	t.Helper()

	one := resource("r-1")
	quota := plugin.Quota{QuotaId: "q-1", QuotaLimit: 5}
	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		_ = yield(&one, nil) && yield(&quota, nil) && yield(&plugin.Complete{}, nil)
	}))

	got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}))
	if err != nil {
		t.Fatalf("the stream ended with %v", err)
	}
	wantRecords(t, got, []plugin.Record{one, quota, plugin.Complete{}})
}

// checkRecordsAreCopies covers a provider that builds every record in one buffer: a
// record the core already holds does not change when the provider writes the next one.
func checkRecordsAreCopies(t *testing.T, connect Connect) {
	t.Helper()

	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		buffer := []byte(`{"n":1}`)
		reused := plugin.Resource{ResourceId: "r", ResourceType: "T", Properties: buffer}
		if !yield(reused, nil) {
			return
		}
		copy(buffer, `{"n":2}`)
		_ = yield(reused, nil) && yield(plugin.Complete{}, nil)
	}))

	got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}))
	if err != nil {
		t.Fatalf("the stream ended with %v", err)
	}
	wantRecords(t, got, []plugin.Record{
		plugin.Resource{ResourceId: "r", ResourceType: "T", Properties: json.RawMessage(`{"n":1}`)},
		plugin.Resource{ResourceId: "r", ResourceType: "T", Properties: json.RawMessage(`{"n":2}`)},
		plugin.Complete{},
	})
}

// checkErrorCodes covers "A stream ends once, with the complete claim or with an error
// code from the closed set". Each error arrives after two records, which arrive too.
func checkErrorCodes(t *testing.T, connect Connect) {
	t.Helper()

	unknown := errors.New("made-up fault")
	cases := []struct {
		yielded error
		is      error
		code    string
	}{
		{plugin.ErrAccessDenied, plugin.ErrAccessDenied, "AccessDenied"},
		{plugin.ErrNotEnabled, plugin.ErrNotEnabled, "NotEnabled"},
		{plugin.ErrUnsupported, plugin.ErrUnsupported, "Unsupported"},
		{plugin.ErrCredentialsExpired, plugin.ErrCredentialsExpired, "CredentialsExpired"},
		{plugin.ErrThrottled, plugin.ErrThrottled, "Throttled"},
		{plugin.ErrUnavailable, plugin.ErrUnavailable, "Unavailable"},
		{plugin.ErrRecordTooLarge, plugin.ErrRecordTooLarge, "RecordTooLarge"},
		{fmt.Errorf("list buckets: %w", plugin.ErrThrottled), plugin.ErrThrottled, "Throttled"},
		{context.Canceled, context.Canceled, "Canceled"},
		{unknown, nil, "Internal"},
	}
	opened := open(t, connect, collecting(func(_ context.Context, u plugin.Unit, yield func(plugin.Record, error) bool) {
		var which int
		if _, err := fmt.Sscanf(u.CollectorId, "case-%d", &which); err != nil {
			yield(nil, fmt.Errorf("the check sent the unit %q: %w", u.CollectorId, err))
			return
		}
		_ = yield(resource("r-1"), nil) && yield(resource("r-2"), nil) && yield(nil, cases[which].yielded)
	}))

	for which, c := range cases {
		got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: fmt.Sprintf("case-%d", which)}))
		wantRecords(t, got, []plugin.Record{resource("r-1"), resource("r-2")})
		if plugin.ErrorCode(err) != c.code {
			t.Errorf("a stream that ended with %q gave %v, of code %q, want code %q", c.yielded, err, plugin.ErrorCode(err), c.code)
		}
		if c.is != nil && !errors.Is(err, c.is) {
			t.Errorf("a stream that ended with %q gave %v, which is not %q", c.yielded, err, c.is)
		}
		if c.is == nil && errors.Is(err, c.yielded) {
			t.Errorf("a stream that ended with %q gave the provider's own value to the core", c.yielded)
		}
	}
}

// checkCancel covers "Cancelling ends it at once on the core side, and late records are
// dropped". The provider does not stop when it is cancelled, and yields one more record
// when the check lets it go on.
func checkCancel(t *testing.T, connect Connect) {
	t.Helper()

	release := make(chan struct{})
	cancelledInPlugin := make(chan struct{})
	opened := open(t, connect, collecting(func(ctx context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		if !yield(resource("r-1"), nil) {
			return
		}
		<-release
		<-ctx.Done()
		close(cancelledInPlugin)
		_ = yield(resource("late"), nil) && yield(plugin.Complete{}, nil)
	}))

	holdProvider := sync.OnceFunc(func() { close(release) })
	defer holdProvider()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	results := reading(opened.Collect(ctx, plugin.Unit{CollectorId: "c"}), func(int) { cancel() })
	got := awaitValue(t, results, "the end of the cancelled stream, while the provider has not stopped")
	holdProvider()

	wantRecords(t, got.records, []plugin.Record{resource("r-1")})
	if !errors.Is(got.err, context.Canceled) {
		t.Errorf("the cancelled stream ended with %v, want context.Canceled", got.err)
	}
	await(t, cancelledInPlugin, "the provider's context cancelled")
}

// checkCancelWithRecordReady covers "late records are dropped" for a provider that never
// pauses, so that its next record is ready at the moment the core cancels. The core
// cancels inside its loop, and the next thing it gets must be the end of the stream.
func checkCancelWithRecordReady(t *testing.T, connect Connect) {
	t.Helper()

	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		for i := range 1000 {
			if !yield(resource(fmt.Sprintf("r-%04d", i)), nil) {
				return
			}
		}
	}))

	for range 200 {
		ctx, cancel := context.WithCancel(t.Context())
		results := reading(opened.Collect(ctx, plugin.Unit{CollectorId: "c"}), func(int) { cancel() })
		got := awaitValue(t, results, "the end of the cancelled stream")
		cancel()
		if len(got.records) != 1 || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("the cancelled stream gave %d records and ended with %v, want one record and context.Canceled",
				len(got.records), got.err)
		}
	}
}

// checkLeaveEarly covers a core that stops reading a stream before its end: the
// provider's side is cancelled.
func checkLeaveEarly(t *testing.T, connect Connect) {
	t.Helper()

	cancelledInPlugin := make(chan struct{})
	opened := open(t, connect, collecting(func(ctx context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		if !yield(resource("r-1"), nil) {
			return
		}
		<-ctx.Done()
		close(cancelledInPlugin)
	}))

	for _, err := range opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}) {
		if err != nil {
			t.Errorf("the first record came with %v", err)
		}
		break
	}
	await(t, cancelledInPlugin, "the provider's context cancelled")
}

// checkLeaveEarlyIgnored covers a core that stops reading while the provider ignores its
// context and goes on yielding: the provider's next yield reports that the core has
// left, so the provider returns.
func checkLeaveEarlyIgnored(t *testing.T, connect Connect) {
	t.Helper()

	returned := make(chan struct{})
	checkOver := make(chan struct{})
	opened := open(t, connect, collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		defer close(returned)
		// The stream has no end of its own while the check runs: only a yield that
		// refuses the record ends it.
		for yield(resource("r"), nil) {
			select {
			case <-checkOver:
				return
			default:
			}
		}
	}))
	// This runs before the hang-up that open registered, so that a transport that
	// failed the check can still stop its provider.
	t.Cleanup(func() { close(checkOver) })

	for _, err := range opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}) {
		if err != nil {
			t.Errorf("the first record came with %v", err)
		}
		break
	}
	await(t, returned, "the provider returned from the stream the core left")
}

// checkBackpressure covers "When the core stops reading, the plugin blocks". The core
// takes one record and waits until nothing in the test can move. A transport that kept
// taking records would let the provider reach its last one.
func checkBackpressure(t *testing.T, connect Connect) {
	t.Helper()

	const total = 20000
	synctest.Test(t, func(t *testing.T) {
		var produced atomic.Int32
		opened := open(t, connect, counting(&produced, total))

		read := 0
		for _, err := range opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}) {
			if err != nil {
				t.Fatalf("the stream ended with %v", err)
			}
			read++
			if read == 1 {
				wantProviderBlocked(t, &produced, total)
			}
		}
		if read != total+1 {
			t.Errorf("the core read %d records, want %d and the claim", read, total)
		}
	})
}

// counting returns a session whose unit yields total records and the claim, and counts
// each record before it yields it.
func counting(produced *atomic.Int32, total int) session {
	return collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		for i := range total {
			produced.Add(1)
			if !yield(resource(fmt.Sprintf("r-%05d", i)), nil) {
				return
			}
		}
		yield(plugin.Complete{}, nil)
	})
}

// wantProviderBlocked waits until no goroutine of the test can move, and fails when the
// provider has by then yielded every record.
func wantProviderBlocked(t *testing.T, produced *atomic.Int32, total int32) {
	t.Helper()

	synctest.Wait()
	if produced.Load() == total {
		t.Errorf("the provider yielded all %d records while the core had read one", total)
	}
}

// checkRecordCap covers "One cap on record size, MaxRecordBytes, applies everywhere". A
// record's size is the length of its JSON encoding. A record of exactly the cap arrives.
// A record one byte longer does not, and its stream ends with ErrRecordTooLarge.
func checkRecordCap(t *testing.T, connect Connect) {
	t.Helper()

	atCap := resourceOfSize(t, plugin.MaxRecordBytes)
	overCap := resourceOfSize(t, plugin.MaxRecordBytes+1)
	opened := open(t, connect, collecting(func(_ context.Context, u plugin.Unit, yield func(plugin.Record, error) bool) {
		if u.CollectorId == "at the cap" {
			_ = yield(atCap, nil) && yield(plugin.Complete{}, nil)
			return
		}
		_ = yield(resource("r-1"), nil) && yield(overCap, nil) && yield(plugin.Complete{}, nil)
	}))

	got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "at the cap"}))
	if err != nil {
		t.Fatalf("the stream with a record at the cap ended with %v", err)
	}
	wantRecords(t, got, []plugin.Record{atCap, plugin.Complete{}})

	got, err = drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "over the cap"}))
	if !errors.Is(err, plugin.ErrRecordTooLarge) {
		t.Errorf("the stream with a record over the cap ended with %v, want ErrRecordTooLarge", err)
	}
	wantRecords(t, got, []plugin.Record{resource("r-1")})
}

// resourceOfSize returns a resource whose size is exactly size bytes. Its filler is the
// character <, which counts as one byte each: a record's size is the length of its JSON
// encoding with <, > and & left as they are.
func resourceOfSize(t *testing.T, size int) plugin.Resource {
	t.Helper()

	sized := plugin.Resource{ResourceId: "sized", Properties: json.RawMessage(`""`)}
	empty, err := json.Marshal(sized)
	if err != nil {
		t.Fatalf("encode the empty sized resource: %v", err)
	}
	sized.Properties = json.RawMessage(`"` + strings.Repeat("<", size-len(empty)) + `"`)
	return sized
}

// checkHangUp covers "a plugin exits when its stdin closes": when the core hangs up, the
// serving side cancels the stream that is open and stops, and the hang-up returns only
// when the provider has returned. The core's stream ends with an error.
func checkHangUp(t *testing.T, connect Connect) {
	t.Helper()

	firstRead := make(chan struct{})
	checkOver := make(chan struct{})
	var providerReturned atomic.Bool
	served := collecting(func(ctx context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		defer providerReturned.Store(true)
		if !yield(resource("r-1"), nil) {
			return
		}
		select {
		case <-ctx.Done():
			yield(nil, ctx.Err())
		case <-checkOver:
		}
	})
	core, hangUp := connectOnce(t, connect, provider{
		open: func(context.Context, map[string]string) (plugin.Session, error) { return served, nil },
	})
	// This runs before the hang-up that connectOnce registered, so that a transport that
	// failed the check can still stop its provider.
	t.Cleanup(func() { close(checkOver) })
	opened, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}

	results := reading(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}), func(read int) {
		if read == 1 {
			close(firstRead)
		}
	})

	await(t, firstRead, "the first record at the core")
	if err := hangUpWithin(t, hangUp); err != nil {
		t.Errorf("the serving side stopped with %v, want no error", err)
	}
	if !providerReturned.Load() {
		t.Error("the hang-up returned while the provider was still inside its stream")
	}
	got := awaitValue(t, results, "the end of the stream that was open at the hang-up")
	wantRecords(t, got.records, []plugin.Record{resource("r-1")})
	if plugin.ErrorCode(got.err) != "Internal" {
		t.Errorf("the stream that was open at the hang-up ended with %v, want an error of code Internal", got.err)
	}
}

// checkHangUpWhileNotReading covers a hang-up while the core holds a record and reads no
// further: the provider's side is cancelled all the same, and the hang-up returns. The
// provider here returns with no error when it is cancelled, and the core's stream still
// ends with one.
func checkHangUpWhileNotReading(t *testing.T, connect Connect) {
	t.Helper()

	// The check is over when this function returns, also when it failed: a transport
	// that did not cancel the provider can then still stop it.
	checkOver := make(chan struct{})
	defer close(checkOver)
	hangUpWhileNotReading(t, connect, func(ctx context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		if yield(resource("r-1"), nil) {
			select {
			case <-ctx.Done():
			case <-checkOver:
			}
		}
	})
}

// checkHangUpWhileYielding covers a hang-up while the core reads no further and the
// provider, which ignores its context, is blocked in its next yield: that yield ends,
// and the hang-up returns.
func checkHangUpWhileYielding(t *testing.T, connect Connect) {
	t.Helper()

	hangUpWhileNotReading(t, connect, func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		_ = yield(resource("r-1"), nil) && yield(resource("r-2"), nil)
	})
}

// hangUpWhileNotReading hangs up while the core holds the first record of a stream and
// reads no further. The hang-up has to return, and the stream has to end with an error.
func hangUpWhileNotReading(
	t *testing.T, connect Connect, provide func(context.Context, plugin.Unit, func(plugin.Record, error) bool),
) {
	t.Helper()

	firstRead := make(chan struct{})
	resume := make(chan struct{})
	served := collecting(provide)
	core, hangUp := connectOnce(t, connect, provider{
		open: func(context.Context, map[string]string) (plugin.Session, error) { return served, nil },
	})
	opened, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}

	results := reading(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}), func(read int) {
		if read == 1 {
			close(firstRead)
			<-resume
		}
	})

	await(t, firstRead, "the first record at the core")
	// The core reads on when the check ends, also when it ends by failing: a transport
	// may wait for that before its hang-up returns.
	readOn := sync.OnceFunc(func() { close(resume) })
	defer readOn()
	stopped := hangUpWithin(t, hangUp)
	readOn()
	if stopped != nil {
		t.Errorf("the serving side stopped with %v, want no error", stopped)
	}
	if got := awaitValue(t, results, "the end of the stream"); plugin.ErrorCode(got.err) != "Internal" {
		t.Errorf("the stream that was open at the hang-up ended with %v, want an error of code Internal", got.err)
	}
}

// checkCallsAfterHangUp covers the core's side after a hang-up: every call fails, and a
// new stream ends with an error and no record.
func checkCallsAfterHangUp(t *testing.T, connect Connect) {
	t.Helper()

	served := collecting(func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
		_ = yield(resource("r-1"), nil) && yield(plugin.Complete{}, nil)
	})
	served.partitions = func(context.Context) ([]plugin.Partition, error) { return nil, nil }
	served.subAccounts = func(context.Context, plugin.Partition) ([]plugin.SubAccount, error) { return nil, nil }
	served.regions = func(context.Context, plugin.SubAccount) ([]plugin.Region, error) { return nil, nil }
	served.permissions = func(context.Context, plugin.SubAccount) (plugin.PermissionCheck, error) {
		return plugin.PermissionCheck{}, nil
	}
	served.closed = func() error { return nil }
	core, hangUp := connectOnce(t, connect, provider{
		open: func(context.Context, map[string]string) (plugin.Session, error) { return served, nil },
	})
	opened, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}
	if stopped := hangUpWithin(t, hangUp); stopped != nil {
		t.Fatalf("hang up: %v", stopped)
	}

	if _, failure := core.Open(t.Context(), nil); failure == nil {
		t.Error("Open after the hang-up gave no error")
	}
	if _, failure := opened.Partitions(t.Context()); failure == nil {
		t.Error("Partitions after the hang-up gave no error")
	}
	if _, failure := opened.SubAccounts(t.Context(), plugin.Partition{}); failure == nil {
		t.Error("SubAccounts after the hang-up gave no error")
	}
	if _, failure := opened.Regions(t.Context(), plugin.SubAccount{}); failure == nil {
		t.Error("Regions after the hang-up gave no error")
	}
	if _, failure := opened.CheckPermissions(t.Context(), plugin.SubAccount{}); failure == nil {
		t.Error("CheckPermissions after the hang-up gave no error")
	}
	got, err := drain(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}))
	if err == nil || len(got) != 0 {
		t.Errorf("a stream started after the hang-up gave %d records and the error %v, want no record and an error", len(got), err)
	}
	// The close comes last: a transport may fail a call on a session for the close
	// alone, which would hide what the hang-up does to the calls above.
	if failure := opened.Close(); failure == nil {
		t.Error("closing the session after the hang-up gave no error")
	}
}
