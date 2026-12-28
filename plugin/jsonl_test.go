package plugin_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/icearp/disco/plugin"
	"github.com/icearp/disco/plugin/transporttest"
)

// patience is how long a test waits for a line that must come.
const patience = 30 * time.Second

// end is one side's end of the two pipes between a plugin and the core.
type end struct {
	io.Reader
	io.Writer

	closing func() error

	// stopReading closes the reading side of the core's end, so that the plugin's next
	// write fails.
	stopReading func() error

	// stopWriting ends the output of the plugin's end and leaves its stdin open.
	stopWriting func() error
}

func (e end) Close() error { return e.closing() }

// pipes returns the core's end and the plugin's end of two pipes in memory. They close
// in the order of a plugin's process: the core hangs up by closing the plugin's stdin
// and reads on, and the plugin's exit closes both of the plugin's ends. They differ
// from a process's pipes in two ways: a write waits until the other side reads, and a
// write to an end whose reader has stopped fails, where a process would get SIGPIPE.
func pipes() (core, plug end) {
	stdin, toStdin := io.Pipe()
	fromStdout, stdout := io.Pipe()
	core = end{Reader: fromStdout, Writer: toStdin, closing: toStdin.Close, stopReading: fromStdout.Close}
	plug = end{Reader: stdin, Writer: stdout, stopWriting: stdout.Close, closing: func() error {
		return errors.Join(stdout.Close(), stdin.Close())
	}}
	return core, plug
}

func jsonLines(t *testing.T) plugin.Transport {
	t.Helper()

	transport, known := plugin.Lookup("jsonl")
	if !known {
		t.Fatal("the plugin module has no transport named jsonl")
	}
	return transport
}

// TestJSONLinesTransport runs the conformance suite of docs/architecture.md, under
// Testing, against the JSON Lines transport.
func TestJSONLinesTransport(t *testing.T) {
	t.Parallel()

	transporttest.Run(t, connectJSONLines)
}

// connectJSONLines serves a provider over JSON Lines on pipes in memory, and returns it
// as the core sees it, with the hang-up that waits for the serving side.
func connectJSONLines(t *testing.T, served plugin.Provider) (plugin.Provider, func() error) {
	t.Helper()

	transport := jsonLines(t)
	coreEnd, pluginEnd := pipes()
	var serving sync.WaitGroup
	var serveErr error
	serving.Go(func() { serveErr = transport.Serve(served, pluginEnd) })

	core, closer, err := transport.Dial(coreEnd)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}
	return core, func() error {
		closeErr := closer.Close()
		serving.Wait()
		return errors.Join(closeErr, serveErr)
	}
}

// scripted is a provider that a test writes as functions.
type scripted struct {
	descriptor plugin.Descriptor
	open       func(ctx context.Context, opts map[string]string) (plugin.Session, error)
}

func (p scripted) Descriptor() plugin.Descriptor { return p.descriptor }

func (p scripted) Open(ctx context.Context, opts map[string]string) (plugin.Session, error) {
	return p.open(ctx, opts)
}

// scriptedSession is a session that a test writes as functions. A function the test
// left out lists nothing.
type scriptedSession struct {
	identity    plugin.Identity
	partitions  func() ([]plugin.Partition, error)
	subAccounts func(plugin.Partition) ([]plugin.SubAccount, error)
	regions     func(plugin.SubAccount) ([]plugin.Region, error)
	permissions func(plugin.SubAccount) (plugin.PermissionCheck, error)
	collect     func(ctx context.Context, u plugin.Unit, yield func(plugin.Record, error) bool)
	closed      func() error
}

func (s scriptedSession) Identity() plugin.Identity { return s.identity }

func (s scriptedSession) Partitions(context.Context) ([]plugin.Partition, error) {
	if s.partitions == nil {
		return nil, nil
	}
	return s.partitions()
}

func (s scriptedSession) SubAccounts(_ context.Context, p plugin.Partition) ([]plugin.SubAccount, error) {
	if s.subAccounts == nil {
		return nil, nil
	}
	return s.subAccounts(p)
}

func (s scriptedSession) Regions(_ context.Context, a plugin.SubAccount) ([]plugin.Region, error) {
	if s.regions == nil {
		return nil, nil
	}
	return s.regions(a)
}

func (s scriptedSession) CheckPermissions(_ context.Context, a plugin.SubAccount) (plugin.PermissionCheck, error) {
	if s.permissions == nil {
		return plugin.PermissionCheck{}, nil
	}
	return s.permissions(a)
}

func (s scriptedSession) Collect(ctx context.Context, u plugin.Unit) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		if s.collect != nil {
			s.collect(ctx, u, yield)
		}
	}
}

func (s scriptedSession) Close() error {
	if s.closed == nil {
		return nil
	}
	return s.closed()
}

// asCore is a test that plays the core against a served plugin, one line at a time.
type asCore struct {
	t       *testing.T
	pipes   end
	answers <-chan string
	hangUp  func() error

	// log holds what the plugin's side has written to its log.
	log *logBuffer
}

// logBuffer is a log that a test reads while the plugin's side writes it.
type logBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// serve runs the JSON Lines side of a plugin for a provider, and returns the test's
// hold on its pipes.
func serve(t *testing.T, p plugin.Provider) *asCore {
	t.Helper()

	log := &logBuffer{}
	transport := plugin.JSONLinesLoggingTo(slog.New(slog.NewTextHandler(log, nil)))
	coreEnd, pluginEnd := pipes()
	var serving sync.WaitGroup
	var serveErr error
	serving.Go(func() { serveErr = transport.Serve(p, pluginEnd) })

	answers := make(chan string)
	serving.Go(func() {
		defer close(answers)
		lines := bufio.NewReader(coreEnd)
		for {
			line, err := lines.ReadString('\n')
			if err != nil {
				return
			}
			answers <- strings.TrimSuffix(line, "\n")
		}
	})

	hangUp := sync.OnceValue(func() error {
		closeErr := coreEnd.Close()
		// The answers that nobody waits for are read to their end, so that the plugin
		// can stop.
		for range answers {
		}
		serving.Wait()
		return errors.Join(closeErr, serveErr)
	})
	t.Cleanup(func() { _ = hangUp() }) //nolint:errcheck // a test that cares calls hangUp itself
	return &asCore{t: t, pipes: coreEnd, answers: answers, hangUp: hangUp, log: log}
}

// send writes one request line.
func (c *asCore) send(line string) {
	c.t.Helper()

	c.sendCut(line + "\n")
}

// sendCut writes text as it is, with no line end added. The write ends when the plugin's
// side has read the text, so a plugin's side that has stopped reading fails the test
// here.
func (c *asCore) sendCut(text string) {
	c.t.Helper()

	written := make(chan error, 1)
	go func() {
		_, err := io.WriteString(c.pipes, text)
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			c.t.Fatalf("write to the plugin's stdin: %v", err)
		}
	case <-time.After(patience):
		c.t.Fatalf("waited %s for the plugin's side to read %s", patience, text)
	}
}

// want reads the plugin's next lines and compares them with the lines given.
func (c *asCore) want(lines ...string) {
	c.t.Helper()

	for _, want := range lines {
		select {
		case got, open := <-c.answers:
			if !open {
				c.t.Fatalf("the plugin's output ended, want the line %s", want)
			}
			if got != want {
				c.t.Fatalf("the plugin wrote\n     %s\nwant %s", got, want)
			}
		case <-time.After(patience):
			c.t.Fatalf("waited %s for the line %s", patience, want)
		}
	}
}

// The lines of the wire example in docs/architecture.md, under Provider contract.
const (
	exampleDescribe   = `{"id":1,"op":"describe"}`
	exampleDescriptor = `{"id":1,"descriptor":{"Key":"aws","ContractVersion":"1.0"}}`
	exampleOpen       = `{"id":2,"op":"open","options":{"profile":"prod"}}`
	exampleIdentity   = `{"id":2,"identity":{"PrincipalId":"arn:aws:iam::123456789012:role/audit","SubAccountId":"123456789012"}}`
	exampleCollect    = `{"id":7,"op":"collect","unit":{"CollectorId":"aws.ec2.instance","PartitionId":"aws","SubAccountId":"123456789012","RegionId":"us-east-1"}}`
	exampleResource   = `{"id":7,"resource":{"ResourceId":"arn:aws:ec2:us-east-1:123456789012:instance/i-0abc","ResourceType":"AWS::EC2::Instance"}}`
	exampleEnd        = `{"id":7,"end":true,"complete":true,"records":1}`
)

// exampleProvider is the plugin of the wire example.
func exampleProvider(session scriptedSession) scripted {
	session.identity = plugin.Identity{
		PrincipalId:  "arn:aws:iam::123456789012:role/audit",
		SubAccountId: "123456789012",
	}
	return scripted{
		descriptor: plugin.Descriptor{Key: "aws", ContractVersion: "1.0"},
		open: func(context.Context, map[string]string) (plugin.Session, error) {
			return session, nil
		},
	}
}

func exampleInstance() plugin.Resource {
	return plugin.Resource{
		ResourceId:   "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc",
		ResourceType: "AWS::EC2::Instance",
	}
}

// TestJSONLinesPluginWritesTheWireExample sends the core's lines of the design's wire
// example to a served plugin, and wants the plugin's lines of that example back.
func TestJSONLinesPluginWritesTheWireExample(t *testing.T) {
	t.Parallel()

	var gotUnit plugin.Unit
	core := serve(t, exampleProvider(scriptedSession{
		collect: func(_ context.Context, u plugin.Unit, yield func(plugin.Record, error) bool) {
			gotUnit = u
			_ = yield(exampleInstance(), nil) && yield(plugin.Complete{}, nil)
		},
	}))

	core.send(exampleDescribe)
	core.want(exampleDescriptor)
	core.send(exampleOpen)
	core.want(exampleIdentity)
	core.send(exampleCollect)
	core.want(exampleResource, exampleEnd)

	wantUnit := plugin.Unit{
		CollectorId: "aws.ec2.instance", PartitionId: "aws", SubAccountId: "123456789012", RegionId: "us-east-1",
	}
	if gotUnit != wantUnit {
		t.Errorf("the provider was asked for %+v, want %+v", gotUnit, wantUnit)
	}
}

// TestJSONLinesPluginAnswers covers the lines the wire example does not show. Each is a
// candidate in docs/architecture.md, under Transports.
func TestJSONLinesPluginAnswers(t *testing.T) {
	t.Parallel()

	usage := 3.0
	core := serve(t, exampleProvider(scriptedSession{
		partitions: func() ([]plugin.Partition, error) {
			return []plugin.Partition{{PartitionId: "aws", PartitionName: "<AWS> & more"}}, nil
		},
		subAccounts: func(p plugin.Partition) ([]plugin.SubAccount, error) {
			return []plugin.SubAccount{{SubAccountId: "123456789012", PartitionId: p.PartitionId}}, nil
		},
		regions: func(a plugin.SubAccount) ([]plugin.Region, error) {
			return nil, fmt.Errorf("list the Regions of %s: %w", a.SubAccountId, plugin.ErrAccessDenied)
		},
		collect: func(ctx context.Context, u plugin.Unit, yield func(plugin.Record, error) bool) {
			switch u.CollectorId {
			case "throttled":
				_ = yield(exampleInstance(), nil) && yield(nil, plugin.ErrThrottled)
			case "quota":
				_ = yield(plugin.Quota{QuotaId: "q-1", QuotaLimit: 5, QuotaUsage: &usage}, nil) &&
					yield(plugin.Complete{}, nil)
			case "no claim":
				yield(exampleInstance(), nil)
			case "until cancelled":
				<-ctx.Done()
				yield(nil, ctx.Err())
			}
		},
	}))

	// Before a session is open, a request that needs one fails.
	core.send(`{"id":1,"op":"partitions"}`)
	core.want(`{"id":1,"end":true,"error":"Internal","records":0}`)
	core.send(`{"id":2,"op":"collect","unit":{"CollectorId":"quota"}}`)
	core.want(`{"id":2,"end":true,"error":"Internal","records":0}`)
	core.send(`{"id":3,"op":"close"}`)
	core.want(`{"id":3,"end":true,"error":"Internal","records":0}`)

	core.send(`{"id":4,"op":"open"}`)
	core.want(`{"id":4,"identity":{"PrincipalId":"arn:aws:iam::123456789012:role/audit","SubAccountId":"123456789012"}}`)
	// One process holds one session at a time.
	core.send(`{"id":5,"op":"open"}`)
	core.want(`{"id":5,"end":true,"error":"Internal","records":0}`)

	core.send(`{"id":6,"op":"partitions"}`)
	// The characters <, > and & travel as they are.
	core.want(`{"id":6,"partitions":[{"PartitionId":"aws","PartitionName":"<AWS> & more"}]}`)
	core.send(`{"id":7,"op":"subAccounts","partition":{"PartitionId":"aws-cn"}}`)
	core.want(`{"id":7,"subAccounts":[{"SubAccountId":"123456789012","PartitionId":"aws-cn"}]}`)
	core.send(`{"id":8,"op":"regions","subAccount":{"SubAccountId":"123456789012"}}`)
	core.want(`{"id":8,"end":true,"error":"AccessDenied","records":0}`)

	core.send(`{"id":9,"op":"collect","unit":{"CollectorId":"throttled"}}`)
	core.want(exampleResourceWithID(9), `{"id":9,"end":true,"error":"Throttled","records":1}`)
	core.send(`{"id":10,"op":"collect","unit":{"CollectorId":"quota"}}`)
	core.want(`{"id":10,"quota":{"QuotaId":"q-1","QuotaLimit":5,"QuotaUsage":3}}`, `{"id":10,"end":true,"complete":true,"records":1}`)
	core.send(`{"id":11,"op":"collect","unit":{"CollectorId":"no claim"}}`)
	core.want(exampleResourceWithID(11), `{"id":11,"end":true,"records":1}`)

	// A cancel names the request to stop by its id, and has no answer of its own.
	core.send(`{"id":12,"op":"collect","unit":{"CollectorId":"until cancelled"}}`)
	core.send(`{"id":12,"op":"cancel"}`)
	core.want(`{"id":12,"end":true,"error":"Canceled","records":0}`)
	// A cancel for a request that has ended changes nothing.
	core.send(`{"id":12,"op":"cancel"}`)

	core.send(`{"id":13,"op":"an op from a later contract"}`)
	core.want(`{"id":13,"end":true,"error":"Unsupported","records":0}`)

	core.send(`{"id":14,"op":"close"}`)
	core.want(`{"id":14,"end":true,"records":0}`)
	core.send(`{"id":15,"op":"partitions"}`)
	core.want(`{"id":15,"end":true,"error":"Internal","records":0}`)
	// After the close a session can be opened again.
	core.send(`{"id":16,"op":"open"}`)
	core.want(`{"id":16,"identity":{"PrincipalId":"arn:aws:iam::123456789012:role/audit","SubAccountId":"123456789012"}}`)
}

func exampleResourceWithID(id int) string {
	return strings.Replace(exampleResource, `"id":7`, fmt.Sprintf(`"id":%d`, id), 1)
}

// TestJSONLinesPluginListsNothingAsAnEmptyList covers a list with nothing in it: its
// line still carries the list, so that the line says which request it answers.
func TestJSONLinesPluginListsNothingAsAnEmptyList(t *testing.T) {
	t.Parallel()

	core := serve(t, exampleProvider(scriptedSession{}))

	core.send(`{"id":1,"op":"open"}`)
	core.want(exampleIdentityWithID(1))
	core.send(`{"id":2,"op":"partitions"}`)
	core.want(`{"id":2,"partitions":[]}`)
	core.send(`{"id":3,"op":"subAccounts"}`)
	core.want(`{"id":3,"subAccounts":[]}`)
	core.send(`{"id":4,"op":"regions"}`)
	core.want(`{"id":4,"regions":[]}`)
	core.send(`{"id":5,"op":"checkPermissions"}`)
	core.want(`{"id":5,"permissionCheck":{}}`)
}

func exampleIdentityWithID(id int) string {
	return strings.Replace(exampleIdentity, `"id":2`, fmt.Sprintf(`"id":%d`, id), 1)
}

// TestJSONLinesPluginStopsAtAHangUp covers "a plugin exits when its stdin closes": the
// serving side cancels what runs, closes the session the core left open, and returns
// with no error.
func TestJSONLinesPluginStopsAtAHangUp(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	testOver := make(chan struct{})
	var cancelled, closed bool
	core := serve(t, exampleProvider(scriptedSession{
		collect: func(ctx context.Context, _ plugin.Unit, _ func(plugin.Record, error) bool) {
			close(started)
			select {
			case <-ctx.Done():
				cancelled = true
			case <-testOver:
			}
		},
		closed: func() error { closed = true; return nil },
	}))
	// This runs before the hang-up that serve registered, so that a plugin's side that
	// failed the test can still stop.
	t.Cleanup(func() { close(testOver) })

	core.send(`{"id":1,"op":"open"}`)
	core.want(exampleIdentityWithID(1))
	core.send(`{"id":2,"op":"collect"}`)
	select {
	case <-started:
	case <-time.After(patience):
		t.Fatalf("waited %s for the provider to start the unit", patience)
	}

	stopped := make(chan error, 1)
	go func() { stopped <- core.hangUp() }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Errorf("the serving side stopped with %v, want no error", err)
		}
	case <-time.After(patience):
		t.Fatalf("waited %s for the serving side to stop after the hang-up", patience)
	}
	if !cancelled {
		t.Error("the hang-up did not cancel the stream that was running")
	}
	if !closed {
		t.Error("the hang-up did not close the session the core left open")
	}
}

// TestJSONLinesPluginRefusesALineItCannotRead covers a core that writes something that
// is no request: the serving side stops with an error.
func TestJSONLinesPluginRefusesALineItCannotRead(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		text string
		// wantIs is the reader's own error for the text, where it has one.
		wantIs error
	}{
		"a line that is not JSON":           {text: "not JSON\n"},
		"a request with an id that is text": {text: `{"id":"one","op":"describe"}` + "\n"},
		"an empty line":                     {text: "\n"},
		"an object with no op":              {text: "{}\n"},
		"a line that is null":               {text: "null\n"},
		"a line one byte over the cap":      {text: lineOfLength(plugin.MaxRecordBytes+1024+1) + "\n", wantIs: plugin.ErrLineTooLong},
		"a request cut before its line end": {text: exampleDescribe, wantIs: plugin.ErrCutLine},
	}
	for name, c := range cases {
		core := serve(t, exampleProvider(scriptedSession{}))
		// The plugin's side may stop reading before the whole text is written, and the
		// write then fails. What the serving side returns is the thing under test.
		_, _ = io.WriteString(core.pipes, c.text) //nolint:errcheck // see above
		err := core.hangUp()
		if err == nil {
			t.Errorf("after %s the serving side stopped with no error", name)
		}
		if c.wantIs != nil && !errors.Is(err, c.wantIs) {
			t.Errorf("after %s the serving side stopped with %v, want %v", name, err, c.wantIs)
		}
	}
}

// TestJSONLinesPluginReadsALineAtTheCap covers the longest request line the plugin's
// side reads: MaxRecordBytes and an allowance of 1 KiB, without the line end.
func TestJSONLinesPluginReadsALineAtTheCap(t *testing.T) {
	t.Parallel()

	core := serve(t, exampleProvider(scriptedSession{}))

	const head, tail = `{"id":1,"op":"describe","later":"`, `"}`
	core.send(head + strings.Repeat("a", plugin.MaxRecordBytes+1024-len(head)-len(tail)) + tail)
	core.want(exampleDescriptor)
}

// TestJSONLinesPluginLogsWhatTheWireDoesNotCarry covers the text of an error, which the
// wire leaves out: the plugin's side writes it to its log. It writes nothing for a
// request that the core cancelled, and it writes a line for an answer it could not send.
func TestJSONLinesPluginLogsWhatTheWireDoesNotCarry(t *testing.T) {
	t.Parallel()

	core := serve(t, exampleProvider(scriptedSession{
		regions: func(plugin.SubAccount) ([]plugin.Region, error) {
			return nil, fmt.Errorf("the list's own cause: %w", plugin.ErrAccessDenied)
		},
		collect: func(ctx context.Context, u plugin.Unit, yield func(plugin.Record, error) bool) {
			switch u.CollectorId {
			case "fails":
				yield(nil, fmt.Errorf("the stream's own cause: %w", plugin.ErrThrottled))
			case "cancels itself":
				yield(nil, fmt.Errorf("the provider's own cancel: %w", context.Canceled))
			case "until cancelled":
				<-ctx.Done()
				yield(nil, ctx.Err())
			}
		},
	}))
	wantLogged := func(cause string) {
		t.Helper()
		if !strings.Contains(core.log.String(), cause) {
			t.Errorf("the log does not hold %q:\n%s", cause, core.log)
		}
	}

	core.send(`{"id":1,"op":"open"}`)
	core.want(exampleIdentityWithID(1))
	core.send(`{"id":2,"op":"regions"}`)
	core.want(`{"id":2,"end":true,"error":"AccessDenied","records":0}`)
	wantLogged("the list's own cause")
	core.send(`{"id":3,"op":"collect","unit":{"CollectorId":"fails"}}`)
	core.want(`{"id":3,"end":true,"error":"Throttled","records":0}`)
	wantLogged("the stream's own cause")
	// A cancellation that the provider reports by itself is a cause like any other.
	core.send(`{"id":4,"op":"collect","unit":{"CollectorId":"cancels itself"}}`)
	core.want(`{"id":4,"end":true,"error":"Canceled","records":0}`)
	wantLogged("the provider's own cancel")

	before := core.log.String()
	core.send(`{"id":5,"op":"collect","unit":{"CollectorId":"until cancelled"}}`)
	core.send(`{"id":5,"op":"cancel"}`)
	core.want(`{"id":5,"end":true,"error":"Canceled","records":0}`)
	if after := core.log.String(); after != before {
		t.Errorf("the plugin's side logged a request that the core cancelled:\n%s", strings.TrimPrefix(after, before))
	}

	if err := core.pipes.stopReading(); err != nil {
		t.Fatalf("stop reading the plugin's output: %v", err)
	}
	core.send(`{"id":6,"op":"partitions"}`)
	if err := core.hangUp(); err != nil {
		t.Errorf("the serving side stopped with %v, want no error", err)
	}
	wantLogged("id=6")
}

// TestJSONLinesPluginClosesTheSessionOfACancelledOpen covers a core that cancels an open
// and so never gets its session: the plugin's side closes that session, whether the
// cancel comes while the provider is still opening or after it has answered.
func TestJSONLinesPluginClosesTheSessionOfACancelledOpen(t *testing.T) {
	t.Parallel()

	opening := make(chan struct{})
	closed := make(chan struct{}, 2)
	session := scriptedSession{closed: func() error { closed <- struct{}{}; return nil }}
	wantClosed := func(when string) {
		t.Helper()
		select {
		case <-closed:
		case <-time.After(patience):
			t.Errorf("waited %s for the session to be closed %s", patience, when)
		}
	}
	core := serve(t, scripted{
		open: func(ctx context.Context, opts map[string]string) (plugin.Session, error) {
			if opts["slow"] != "" {
				close(opening)
				// This provider opens the session although its context is cancelled.
				<-ctx.Done()
			}
			return session, nil
		},
	})

	core.send(`{"id":1,"op":"open","options":{"slow":"yes"}}`)
	select {
	case <-opening:
	case <-time.After(patience):
		t.Fatalf("waited %s for the provider to start opening", patience)
	}
	core.send(`{"id":1,"op":"cancel"}`)
	core.want(`{"id":1,"end":true,"error":"Canceled","records":0}`)
	wantClosed("after an open cancelled while it ran")

	core.send(`{"id":2,"op":"open"}`)
	core.want(`{"id":2,"identity":{}}`)
	core.send(`{"id":2,"op":"cancel"}`)
	core.send(`{"id":3,"op":"open"}`)
	core.want(`{"id":3,"identity":{}}`)
	wantClosed("after an open cancelled when it had answered")

	// A cancel that names another request leaves the session alone.
	core.send(`{"id":99,"op":"cancel"}`)
	core.send(`{"id":4,"op":"partitions"}`)
	core.want(`{"id":4,"partitions":[]}`)
}

// asPlugin is a test that plays a plugin against the core's side of the transport.
type asPlugin struct {
	t *testing.T

	// Core is the provider as the core sees it.
	core plugin.Provider

	mu       sync.Mutex
	requests []string
}

// script answers one request of the core. It gets the request's id and op and its whole
// line, and writes answer lines with write. die ends the plugin's output.
type script func(id int, op, line string, write func(format string, args ...any), die func())

// dial connects the core's side to a plugin that the test plays. The plugin answers
// describe by itself and hands every other request to respond, one at a time.
func dial(t *testing.T, respond script) *asPlugin {
	t.Helper()

	coreEnd, pluginEnd := pipes()
	played := &asPlugin{t: t}
	var playing sync.WaitGroup
	playing.Go(func() {
		defer pluginEnd.Close() //nolint:errcheck // the pipes in memory close without an error
		played.play(pluginEnd, respond)
	})

	core, closer, err := jsonLines(t).Dial(coreEnd)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}
	t.Cleanup(func() {
		if err := closer.Close(); err != nil {
			t.Errorf("hang up: %v", err)
		}
		// A plugin that broke the protocol may be stuck in a write that the core no
		// longer reads. The test stops it, as a plugin's host would.
		_ = pluginEnd.Close() //nolint:errcheck // the pipes in memory close without an error
		playing.Wait()
	})
	played.core = core
	return played
}

func (p *asPlugin) play(pipes end, respond script) {
	write := func(format string, args ...any) {
		// A write fails only after the test has ended the plugin's output itself.
		_, _ = fmt.Fprintf(pipes, format+"\n", args...) //nolint:errcheck // see above
	}
	dead := false
	die := func() {
		dead = true
		_ = pipes.Close() //nolint:errcheck // the pipes in memory close without an error
	}

	lines := bufio.NewScanner(pipes)
	for !dead && lines.Scan() {
		var request map[string]any
		if err := json.Unmarshal(lines.Bytes(), &request); err != nil {
			p.t.Errorf("the core wrote a line that is no request: %s", lines.Text())
			return
		}
		id, hasID := request["id"].(float64)
		op, hasOp := request["op"].(string)
		if !hasID || !hasOp {
			p.t.Errorf("the core wrote a request with no id or no op: %s", lines.Text())
			return
		}
		p.mu.Lock()
		p.requests = append(p.requests, lines.Text())
		p.mu.Unlock()

		if op == "describe" {
			write(`{"id":%d,"descriptor":{"Key":"aws","ContractVersion":"1.0"}}`, int(id))
			continue
		}
		respond(int(id), op, lines.Text(), write, die)
	}
}

// wrote returns the request lines the core has written so far.
func (p *asPlugin) wrote() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests)
}

// open opens a session, which the plugin's script has to answer.
func (p *asPlugin) open() plugin.Session {
	p.t.Helper()

	opened, err := p.core.Open(p.t.Context(), map[string]string{"profile": "prod"})
	if err != nil {
		p.t.Fatalf("open the session: %v", err)
	}
	return opened
}

const identityLine = `{"id":%d,"identity":{"PrincipalId":"arn:aws:iam::123456789012:role/audit","SubAccountId":"123456789012"}}`

// TestJSONLinesCoreWritesTheWireExample makes the calls of the design's wire example,
// and wants the core's lines of that example on the wire. The ids are the core's own.
func TestJSONLinesCoreWritesTheWireExample(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "collect":
			write(`{"id":%d,"resource":{"ResourceId":"arn:aws:ec2:us-east-1:123456789012:instance/i-0abc","ResourceType":"AWS::EC2::Instance"}}`, id)
			write(`{"id":%d,"end":true,"complete":true,"records":1}`, id)
		case "partitions", "subAccounts", "regions":
			write(`{"id":%d,"%s":[]}`, id, op)
		case "checkPermissions":
			write(`{"id":%d,"permissionCheck":{"Missing":["ec2:DescribeInstances"]}}`, id)
		case "close":
			write(`{"id":%d,"end":true,"records":0}`, id)
		}
	})

	if got := played.core.Descriptor(); got.Key != "aws" || got.ContractVersion != "1.0" {
		t.Errorf("the descriptor is %+v, want the one the plugin described", got)
	}
	opened := played.open()
	wantIdentity := plugin.Identity{PrincipalId: "arn:aws:iam::123456789012:role/audit", SubAccountId: "123456789012"}
	if got := opened.Identity(); got.PrincipalId != wantIdentity.PrincipalId || got.SubAccountId != wantIdentity.SubAccountId {
		t.Errorf("the identity is %+v, want %+v", got, wantIdentity)
	}

	unit := plugin.Unit{CollectorId: "aws.ec2.instance", PartitionId: "aws", SubAccountId: "123456789012", RegionId: "us-east-1"}
	got, err := collected(opened.Collect(t.Context(), unit))
	if err != nil {
		t.Fatalf("the stream ended with %v", err)
	}
	if want := []plugin.Record{exampleInstance(), plugin.Complete{}}; !sameRecords(got, want) {
		t.Errorf("the stream gave %#v, want %#v", got, want)
	}

	if _, err = opened.Partitions(t.Context()); err != nil {
		t.Errorf("Partitions: %v", err)
	}
	if _, err = opened.SubAccounts(t.Context(), plugin.Partition{PartitionId: "aws"}); err != nil {
		t.Errorf("SubAccounts: %v", err)
	}
	if _, err = opened.Regions(t.Context(), plugin.SubAccount{SubAccountId: "123456789012"}); err != nil {
		t.Errorf("Regions: %v", err)
	}
	checked, err := opened.CheckPermissions(t.Context(), plugin.SubAccount{SubAccountId: "123456789012"})
	if err != nil || !slices.Equal(checked.Missing, []string{"ec2:DescribeInstances"}) {
		t.Errorf("CheckPermissions gave %+v and the error %v", checked, err)
	}
	if err = opened.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}

	want := []string{
		exampleDescribe,
		exampleOpen,
		strings.Replace(exampleCollect, `"id":7`, `"id":3`, 1),
		// The lines below are candidates in docs/architecture.md, under Transports.
		`{"id":4,"op":"partitions"}`,
		`{"id":5,"op":"subAccounts","partition":{"PartitionId":"aws"}}`,
		`{"id":6,"op":"regions","subAccount":{"SubAccountId":"123456789012"}}`,
		`{"id":7,"op":"checkPermissions","subAccount":{"SubAccountId":"123456789012"}}`,
		`{"id":8,"op":"close"}`,
	}
	if got := played.wrote(); !slices.Equal(got, want) {
		t.Errorf("the core wrote\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// within returns a context that ends when the test's patience does, so that a stream
// the transport fails to end fails its test and does not stall it.
func within(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), patience)
	t.Cleanup(cancel)
	return ctx
}

// isBroken reports whether an error is the transport's own, of code Internal, and not
// the end of the test's patience, which has that code too.
func isBroken(err error) bool {
	return plugin.ErrorCode(err) == "Internal" && !errors.Is(err, context.DeadlineExceeded)
}

// collected drains a stream.
func collected(stream iter.Seq2[plugin.Record, error]) ([]plugin.Record, error) {
	var got []plugin.Record
	for record, err := range stream {
		if err != nil {
			return got, err
		}
		got = append(got, record)
	}
	return got, nil
}

// sameRecords compares records by their JSON encodings and their types.
func sameRecords(got, want []plugin.Record) bool {
	return fmt.Sprintf("%#v", got) == fmt.Sprintf("%#v", want)
}

// TestJSONLinesStreamEndings covers how the core reads the end of a stream: "A unit's
// listing counts as complete only when its end line carries the claim", and "the core
// fails the unit when it received a different number".
func TestJSONLinesStreamEndings(t *testing.T) {
	t.Parallel()

	const record = `{"id":%d,"resource":{"ResourceId":"r"}}`
	cases := []struct {
		name string
		// lines are what the plugin writes for the stream. A line "die" ends its output.
		lines       []string
		wantRecords int
		wantClaim   bool
		wantIs      error
		wantCode    string
	}{
		{name: "the claim with the right count", lines: []string{record, `{"id":%d,"end":true,"complete":true,"records":1}`}, wantRecords: 1, wantClaim: true},
		{name: "the claim with a count too high", lines: []string{record, `{"id":%d,"end":true,"complete":true,"records":2}`}, wantRecords: 1, wantIs: plugin.ErrRecordCount, wantCode: "Internal"},
		{name: "the claim with a count too low", lines: []string{record, record, `{"id":%d,"end":true,"complete":true,"records":1}`}, wantRecords: 2, wantIs: plugin.ErrRecordCount, wantCode: "Internal"},
		{name: "the claim with no count", lines: []string{record, `{"id":%d,"end":true,"complete":true}`}, wantRecords: 1, wantIs: plugin.ErrRecordCount, wantCode: "Internal"},
		{name: "an end with no claim", lines: []string{record, `{"id":%d,"end":true,"records":1}`}, wantRecords: 1},
		{name: "an error code", lines: []string{record, `{"id":%d,"end":true,"error":"Throttled","records":1}`}, wantRecords: 1, wantIs: plugin.ErrThrottled, wantCode: "Throttled"},
		{name: "an error code with the claim", lines: []string{`{"id":%d,"end":true,"complete":true,"error":"AccessDenied","records":0}`}, wantIs: plugin.ErrAccessDenied, wantCode: "AccessDenied"},
		{name: "an error code and a wrong count", lines: []string{record, `{"id":%d,"end":true,"error":"Throttled","records":5}`}, wantRecords: 1, wantIs: plugin.ErrRecordCount, wantCode: "Internal"},
		{name: "a code of a later contract", lines: []string{`{"id":%d,"end":true,"error":"NotInventedYet","records":0}`}, wantCode: "Internal"},
		{name: "a record of a later contract", lines: []string{`{"id":%d,"widget":{"WidgetId":"w"}}`, `{"id":%d,"end":true,"complete":true,"records":1}`}, wantCode: "Internal"},
		{name: "a quota", lines: []string{`{"id":%d,"quota":{"QuotaId":"q"}}`, `{"id":%d,"end":true,"complete":true,"records":1}`}, wantRecords: 1, wantClaim: true},
		{name: "a field of a later contract", lines: []string{`{"id":%d,"resource":{"ResourceId":"r","Later":1},"later":true}`, `{"id":%d,"end":true,"complete":true,"records":1,"later":"x"}`}, wantRecords: 1, wantClaim: true},
		{name: "the plugin's output ends", lines: []string{record, "die"}, wantRecords: 1, wantCode: "Internal"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			played := dial(t, func(id int, op, _ string, write func(string, ...any), die func()) {
				if op == "open" {
					write(identityLine, id)
					return
				}
				for _, line := range c.lines {
					if line == "die" {
						die()
						return
					}
					write(line, id)
				}
			})

			got, err := collected(played.open().Collect(within(t), plugin.Unit{CollectorId: "c"}))
			claimed := len(got) > 0 && got[len(got)-1] == plugin.Record(plugin.Complete{})
			if claimed {
				got = got[:len(got)-1]
			}
			if len(got) != c.wantRecords || claimed != c.wantClaim {
				t.Errorf("the stream gave %d records and claim %t, want %d and %t", len(got), claimed, c.wantRecords, c.wantClaim)
			}
			if code := plugin.ErrorCode(err); code != c.wantCode || errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("the stream ended with %v, of code %q, want the code %q", err, code, c.wantCode)
			}
			if c.wantIs != nil && !errors.Is(err, c.wantIs) {
				t.Errorf("the stream ended with %v, want %v", err, c.wantIs)
			}
		})
	}
}

// TestJSONLinesAnswerErrors covers a request with one answer that the plugin ends with
// an error code, or answers with a line that lacks the answer.
func TestJSONLinesAnswerErrors(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "partitions":
			write(`{"id":%d,"end":true,"error":"CredentialsExpired"}`, id)
		case "subAccounts":
			write(`{"id":%d,"end":true,"error":"NotInventedYet"}`, id)
		case "close":
			write(`{"id":%d,"end":true,"error":"Unavailable"}`, id)
		}
	})
	opened := played.open()

	if _, err := opened.Partitions(t.Context()); !errors.Is(err, plugin.ErrCredentialsExpired) {
		t.Errorf("Partitions gave %v, want ErrCredentialsExpired", err)
	}
	if _, err := opened.SubAccounts(t.Context(), plugin.Partition{}); plugin.ErrorCode(err) != "Internal" {
		t.Errorf("SubAccounts gave %v, want an error of code Internal", err)
	}
	if err := opened.Close(); !errors.Is(err, plugin.ErrUnavailable) {
		t.Errorf("Close gave %v, want ErrUnavailable", err)
	}
}

// TestJSONLinesOpenWithoutAnIdentity covers an answer to open that carries no identity.
func TestJSONLinesOpenWithoutAnIdentity(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, _, _ string, write func(string, ...any), _ func()) {
		write(`{"id":%d}`, id)
	})

	if _, err := played.core.Open(t.Context(), nil); plugin.ErrorCode(err) != "Internal" {
		t.Errorf("Open gave %v, want an error of code Internal", err)
	}
}

// TestJSONLinesDialNeedsADescriptor covers a plugin whose first answer carries no
// descriptor: the core's side does not come up.
func TestJSONLinesDialNeedsADescriptor(t *testing.T) {
	t.Parallel()

	for _, first := range []string{`{"id":1}`, `{"id":1,"end":true,"error":"Internal"}`} {
		coreEnd, pluginEnd := pipes()
		hungUp := make(chan struct{})
		var playing sync.WaitGroup
		playing.Go(func() {
			defer pluginEnd.Close() //nolint:errcheck // the pipes in memory close without an error
			requests := bufio.NewScanner(pluginEnd)
			if requests.Scan() {
				_, _ = fmt.Fprintln(pluginEnd, first) //nolint:errcheck // the core reads until this plugin closes
			}
			// The plugin lives on until the core closes the plugin's stdin.
			if !requests.Scan() {
				close(hungUp)
			}
		})

		_, _, err := jsonLines(t).Dial(coreEnd)
		if plugin.ErrorCode(err) != "Internal" {
			t.Errorf("after the first answer %s, Dial gave %v, want an error of code Internal", first, err)
		}
		select {
		case <-hungUp:
		case <-time.After(patience):
			t.Errorf("waited %s for Dial to hang up on the plugin it refused", patience)
			_ = coreEnd.Close() //nolint:errcheck // the pipes in memory close without an error
		}
		playing.Wait()
	}
}

// TestJSONLinesLineAfterTheEnd covers a plugin that writes a line for a request it has
// already ended: the request is over, so the line breaks the protocol.
func TestJSONLinesLineAfterTheEnd(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "collect":
			write(`{"id":%d,"end":true,"complete":true,"records":0}`, id)
			write(`{"id":%d,"resource":{"ResourceId":"after the end"}}`, id)
		}
	})
	opened := played.open()

	if got, err := collected(opened.Collect(within(t), plugin.Unit{CollectorId: "c"})); err != nil || len(got) != 1 {
		t.Errorf("the stream gave %d records and %v, want the claim alone", len(got), err)
	}
	if _, err := opened.Partitions(within(t)); !isBroken(err) {
		t.Errorf("after a line for an ended request, a request gave %v, want an error of code Internal", err)
	}
}

// TestJSONLinesHangUpWaitsForThePluginsOutput covers "the core closes stdin, the plugin
// exits, and only then does the core stop reading stdout": the hang-up returns when the
// plugin has closed its output, and not before.
func TestJSONLinesHangUpWaitsForThePluginsOutput(t *testing.T) {
	t.Parallel()

	coreEnd, pluginEnd := pipes()
	var exited atomic.Bool
	var playing sync.WaitGroup
	playing.Go(func() {
		requests := bufio.NewScanner(pluginEnd)
		if requests.Scan() {
			_, _ = fmt.Fprintln(pluginEnd, exampleDescriptor) //nolint:errcheck // the core reads until this plugin closes
		}
		// The plugin's stdin ends at the hang-up. The plugin then gives up its
		// goroutine once, as a process that takes a moment to exit.
		for requests.Scan() {
		}
		runtime.Gosched()
		exited.Store(true)
		_ = pluginEnd.Close() //nolint:errcheck // the pipes in memory close without an error
	})

	_, closer, err := jsonLines(t).Dial(coreEnd)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}
	if err := closer.Close(); err != nil {
		t.Errorf("hang up: %v", err)
	}
	if !exited.Load() {
		t.Error("the hang-up returned before the plugin had closed its output")
	}
	playing.Wait()
}

// TestJSONLinesOutputCutInALine covers a plugin that dies in the middle of a line: the
// line is not read, even when the part that arrived is a whole end line with the claim.
func TestJSONLinesOutputCutInALine(t *testing.T) {
	t.Parallel()

	coreEnd, pluginEnd := pipes()
	var playing sync.WaitGroup
	playing.Go(func() {
		defer pluginEnd.Close() //nolint:errcheck // the pipes in memory close without an error
		requests := bufio.NewScanner(pluginEnd)
		answers := []string{
			exampleDescriptor + "\n",
			exampleIdentity + "\n",
			`{"id":3,"resource":{"ResourceId":"r"}}` + "\n" + `{"id":3,"end":true,"complete":true,"records":1}`,
		}
		for _, answer := range answers {
			if !requests.Scan() {
				return
			}
			_, _ = io.WriteString(pluginEnd, answer) //nolint:errcheck // the core reads until this plugin closes
		}
	})

	core, closer, err := jsonLines(t).Dial(coreEnd)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}
	opened, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}
	got, err := collected(opened.Collect(within(t), plugin.Unit{CollectorId: "c"}))
	if len(got) != 1 || !errors.Is(err, plugin.ErrCutLine) {
		t.Errorf("the stream gave %d records and %v, want one record and the error of a cut line", len(got), err)
	}
	if err := closer.Close(); err != nil {
		t.Errorf("hang up: %v", err)
	}
	playing.Wait()
}

// TestJSONLinesAnswerWithoutItsAnswer covers an answer line that lacks what its op is
// answered with. It is an error, and never an empty list or a session that closed.
func TestJSONLinesAnswerWithoutItsAnswer(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "partitions":
			write(`{"id":%d}`, id)
		case "subAccounts":
			write(`{"id":%d,"regions":[]}`, id)
		case "regions":
			write(`{"id":%d,"end":true,"records":0}`, id)
		case "checkPermissions":
			write(`{"id":%d,"regions":[]}`, id)
		case "close":
			write(`{"id":%d}`, id)
		}
	})
	opened := played.open()

	if got, err := opened.Partitions(within(t)); !isBroken(err) {
		t.Errorf("Partitions gave %v and %v, want an error of code Internal", got, err)
	}
	if got, err := opened.SubAccounts(within(t), plugin.Partition{}); !isBroken(err) {
		t.Errorf("SubAccounts gave %v and %v, want an error of code Internal", got, err)
	}
	if got, err := opened.Regions(within(t), plugin.SubAccount{}); !isBroken(err) {
		t.Errorf("Regions gave %v and %v, want an error of code Internal", got, err)
	}
	if got, err := opened.CheckPermissions(within(t), plugin.SubAccount{}); !isBroken(err) {
		t.Errorf("CheckPermissions gave %v and %v, want an error of code Internal", got, err)
	}
	if err := opened.Close(); !isBroken(err) {
		t.Errorf("Close gave %v, want an error of code Internal", err)
	}
}

// TestJSONLinesSecondAnswer covers a plugin that writes a second line for a request
// with one answer: the request is over, so the line breaks the protocol.
func TestJSONLinesSecondAnswer(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "partitions":
			write(`{"id":%d,"partitions":[]}`, id)
			write(`{"id":%d,"partitions":[]}`, id)
		}
	})
	opened := played.open()

	if _, err := opened.Partitions(within(t)); err != nil {
		t.Errorf("Partitions gave %v, want its first answer", err)
	}
	if _, err := opened.Regions(within(t), plugin.SubAccount{}); !isBroken(err) {
		t.Errorf("after a second answer to one request, a request gave %v, want an error of code Internal", err)
	}
}

// TestJSONLinesCancelOfACall covers the cancel of a request with one answer: the call
// ends at once with the context's error, and the core writes a cancel for the request.
func TestJSONLinesCancelOfACall(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelWritten := make(chan int, 1)
	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "partitions":
			cancel()
		case "cancel":
			cancelWritten <- id
		}
	})
	opened := played.open()

	if _, err := opened.Partitions(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("the cancelled call gave %v, want context.Canceled", err)
	}
	select {
	case id := <-cancelWritten:
		if id != 3 {
			t.Errorf("the core cancelled request %d, want request 3", id)
		}
	case <-time.After(patience):
		t.Errorf("waited %s for the core to write a cancel for the call", patience)
	}
}

// TestJSONLinesACallInsideAStreamsLoopWaits covers the rule that follows from "A slow
// reader on one stream: every stream waits": while the core holds a record of a stream
// and does not read on, no other call gets its answer. The call here ends only because
// its context does.
func TestJSONLinesACallInsideAStreamsLoopWaits(t *testing.T) {
	t.Parallel()

	secondSent := make(chan struct{})
	core, hangUp := connectJSONLines(t, exampleProvider(scriptedSession{
		collect: func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
			for range 2 {
				if !yield(exampleInstance(), nil) {
					return
				}
			}
			// The second record has reached the core's side, which cannot hand it on.
			close(secondSent)
			yield(plugin.Complete{}, nil)
		},
	}))
	t.Cleanup(func() {
		if err := hangUp(); err != nil {
			t.Errorf("hang up: %v", err)
		}
	})
	opened, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}

	for _, err := range opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}) {
		if err != nil {
			t.Fatalf("the stream ended with %v", err)
		}
		select {
		case <-secondSent:
		case <-time.After(patience):
			t.Fatalf("waited %s for the plugin to send the second record", patience)
		}
		inside, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		_, err := opened.Partitions(inside)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a call inside the loop over a stream gave %v, want it to wait until its context ended", err)
		}
		break
	}
}

// TestJSONLinesPluginReportsASessionItCouldNotClose covers the session the core left
// open at a hang-up: when closing it fails, the serving side returns that error.
func TestJSONLinesPluginReportsASessionItCouldNotClose(t *testing.T) {
	t.Parallel()

	errStuck := errors.New("the session would not close")
	core := serve(t, exampleProvider(scriptedSession{closed: func() error { return errStuck }}))

	core.send(`{"id":1,"op":"open"}`)
	core.want(exampleIdentityWithID(1))
	if err := core.hangUp(); !errors.Is(err, errStuck) {
		t.Errorf("the serving side stopped with %v, want the error of the session's close", err)
	}
}

// TestJSONLinesPluginReadsOnWhileAnOpenRuns covers the goroutine that reads the core's
// requests: it waits for no call of the provider. While an open is at the provider, a
// cancel for another request, a request and a second open are all read and answered.
func TestJSONLinesPluginReadsOnWhileAnOpenRuns(t *testing.T) {
	t.Parallel()

	opening := make(chan struct{})
	var opens atomic.Int32
	core := serve(t, scripted{
		open: func(ctx context.Context, _ map[string]string) (plugin.Session, error) {
			if opens.Add(1) == 1 {
				close(opening)
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})

	core.send(`{"id":1,"op":"open"}`)
	select {
	case <-opening:
	case <-time.After(patience):
		t.Fatalf("waited %s for the provider to start opening", patience)
	}
	// A cancel for another request has nothing to stop and nothing to wait for.
	core.send(`{"id":7,"op":"cancel"}`)
	core.send(`{"id":2,"op":"describe"}`)
	core.want(`{"id":2,"descriptor":{}}`)
	// One plugin process holds one session, so a second open does not reach the provider.
	core.send(`{"id":3,"op":"open"}`)
	core.want(`{"id":3,"end":true,"error":"Internal","records":0}`)
	core.send(`{"id":1,"op":"cancel"}`)
	core.want(`{"id":1,"end":true,"error":"Canceled","records":0}`)

	if err := core.hangUp(); err != nil {
		t.Errorf("the serving side stopped with %v, want no error", err)
	}
	if got := opens.Load(); got != 1 {
		t.Errorf("the provider was asked to open %d times, want once", got)
	}
}

// TestJSONLinesPluginTakesACancelledOpensSessionAway covers a cancel for an open that
// has answered: the next request finds no session, also while the provider is still
// closing the one the core never got.
func TestJSONLinesPluginTakesACancelledOpensSessionAway(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	session := scriptedSession{closed: func() error { <-release; return nil }}
	core := serve(t, scripted{
		open: func(context.Context, map[string]string) (plugin.Session, error) { return session, nil },
	})
	// This runs before the hang-up that serve registered, which waits for the close.
	t.Cleanup(func() { close(release) })

	core.send(`{"id":1,"op":"open"}`)
	core.want(`{"id":1,"identity":{}}`)
	core.send(`{"id":1,"op":"cancel"}`)
	core.send(`{"id":2,"op":"partitions"}`)
	core.want(`{"id":2,"end":true,"error":"Internal","records":0}`)
}

// TestJSONLinesPluginLogsASessionItCouldNotClose covers the session of a cancelled open
// whose close fails: the core gets no line about it, so the log holds the cause. It
// does so for a cancel while the provider is opening and for one after the answer.
func TestJSONLinesPluginLogsASessionItCouldNotClose(t *testing.T) {
	t.Parallel()

	errStuck := errors.New("the abandoned session's own cause")
	opening := make(chan struct{}, 1)
	session := scriptedSession{closed: func() error { return errStuck }}
	core := serve(t, scripted{
		open: func(ctx context.Context, opts map[string]string) (plugin.Session, error) {
			if opts["slow"] != "" {
				opening <- struct{}{}
				<-ctx.Done()
			}
			return session, nil
		},
	})
	wantLogged := func(times int, when string) {
		t.Helper()
		if got := strings.Count(core.log.String(), errStuck.Error()); got != times {
			t.Errorf("%s, the log holds the cause of the failed close %d times, want %d:\n%s", when, got, times, core.log)
		}
	}

	core.send(`{"id":1,"op":"open","options":{"slow":"yes"}}`)
	select {
	case <-opening:
	case <-time.After(patience):
		t.Fatalf("waited %s for the provider to start opening", patience)
	}
	core.send(`{"id":1,"op":"cancel"}`)
	core.want(`{"id":1,"end":true,"error":"Canceled","records":0}`)
	wantLogged(1, "after an open cancelled while it ran")

	core.send(`{"id":2,"op":"open"}`)
	core.want(`{"id":2,"identity":{}}`)
	core.send(`{"id":2,"op":"cancel"}`)
	// The hang-up waits for the close of the session that the cancel took away.
	if err := core.hangUp(); err != nil {
		t.Errorf("the serving side stopped with %v, want no error", err)
	}
	wantLogged(2, "after an open cancelled when it had answered")
}

// TestJSONLinesClosedSession covers a session the core has closed: every later call on
// it fails on the core's side, and none reaches a session opened since. The wire names
// no session, so the plugin could not tell the two apart.
func TestJSONLinesClosedSession(t *testing.T) {
	t.Parallel()

	core, hangUp := connectJSONLines(t, exampleProvider(scriptedSession{
		partitions: func() ([]plugin.Partition, error) { return []plugin.Partition{{}}, nil },
	}))
	t.Cleanup(func() {
		if err := hangUp(); err != nil {
			t.Errorf("hang up: %v", err)
		}
	})
	first, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the first session: %v", err)
	}
	err = first.Close()
	if err != nil {
		t.Fatalf("close the first session: %v", err)
	}
	second, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the second session: %v", err)
	}

	if _, err := first.Partitions(t.Context()); !errors.Is(err, plugin.ErrSessionClosed) {
		t.Errorf("Partitions on the closed session gave %v, want the error of a closed session", err)
	}
	if _, err := collected(first.Collect(t.Context(), plugin.Unit{CollectorId: "c"})); !errors.Is(err, plugin.ErrSessionClosed) {
		t.Errorf("Collect on the closed session gave %v, want the error of a closed session", err)
	}
	if err := first.Close(); !errors.Is(err, plugin.ErrSessionClosed) {
		t.Errorf("a second Close of the closed session gave %v, want the error of a closed session", err)
	}

	// The second Close of the first session has not closed the second one.
	if got, err := second.Partitions(t.Context()); err != nil || len(got) != 1 {
		t.Errorf("Partitions on the open session gave %d partitions and %v, want 1 and no error", len(got), err)
	}
	if err := second.Close(); err != nil {
		t.Errorf("close the second session: %v", err)
	}
}

// failingAfter is a pipe end whose writes fail once the allowed number have been made.
type failingAfter struct {
	end

	allowed atomic.Int32
	failure error
}

func (f *failingAfter) Write(p []byte) (int, error) {
	if f.allowed.Add(-1) < 0 {
		return 0, f.failure
	}
	return f.end.Write(p)
}

// TestJSONLinesRequestThatCannotBeWritten covers a request the core cannot write: the
// call fails with the error of the write, and waits for no answer.
func TestJSONLinesRequestThatCannotBeWritten(t *testing.T) {
	t.Parallel()

	errBroken := errors.New("the pipe to the plugin broke")
	coreEnd, pluginEnd := pipes()
	writes := &failingAfter{end: coreEnd, failure: errBroken}
	writes.allowed.Store(1) // the describe request of Dial
	transport := jsonLines(t)
	var serving sync.WaitGroup
	serving.Go(func() {
		_ = transport.Serve(exampleProvider(scriptedSession{}), pluginEnd) //nolint:errcheck // the suite covers what Serve returns
	})
	core, closer, err := transport.Dial(writes)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}

	if _, err := core.Open(within(t), nil); !errors.Is(err, errBroken) {
		t.Errorf("Open gave %v, want the error of the write that failed", err)
	}
	if err := closer.Close(); err != nil {
		t.Errorf("hang up: %v", err)
	}
	serving.Wait()
}

// TestJSONLinesReportsAPipeItCouldNotClose covers the end of both sides: each returns
// the error of closing its pipes.
func TestJSONLinesReportsAPipeItCouldNotClose(t *testing.T) {
	t.Parallel()

	errCore, errPlugin := errors.New("the core's pipe would not close"), errors.New("the plugin's pipe would not close")
	coreEnd, pluginEnd := pipes()
	closeCore, closePlugin := coreEnd.closing, pluginEnd.closing
	coreEnd.closing = func() error { return errors.Join(closeCore(), errCore) }
	pluginEnd.closing = func() error { return errors.Join(closePlugin(), errPlugin) }
	transport := jsonLines(t)
	var serving sync.WaitGroup
	var serveErr error
	serving.Go(func() { serveErr = transport.Serve(exampleProvider(scriptedSession{}), pluginEnd) })
	_, closer, err := transport.Dial(coreEnd)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}

	if err := closer.Close(); !errors.Is(err, errCore) {
		t.Errorf("the hang-up gave %v, want the error of closing the core's pipe", err)
	}
	serving.Wait()
	if !errors.Is(serveErr, errPlugin) {
		t.Errorf("the serving side stopped with %v, want the error of closing the plugin's pipe", serveErr)
	}
}

// TestJSONLinesStreamLineWithoutARecord covers a line of a stream that carries no
// record: the stream fails, and the core cancels it at the plugin, which has not ended
// it.
func TestJSONLinesStreamLineWithoutARecord(t *testing.T) {
	t.Parallel()

	cancelled := make(chan int, 1)
	var stream atomic.Int32
	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "collect":
			stream.Store(int32(id)) //nolint:gosec // the core's ids are small
			write(`{"id":%d}`, id)
		case "cancel":
			cancelled <- id
		}
	})
	opened := played.open()

	if _, err := collected(opened.Collect(within(t), plugin.Unit{CollectorId: "c"})); !isBroken(err) {
		t.Errorf("the stream ended with %v, want an error of code Internal", err)
	}
	select {
	case id := <-cancelled:
		if want := int(stream.Load()); id != want {
			t.Errorf("the core cancelled the request %d, want the stream, %d", id, want)
		}
	case <-time.After(patience):
		t.Errorf("waited %s for the core to cancel the stream it gave up", patience)
	}
}

// TestJSONLinesPluginThatIsGone covers a plugin whose output has ended while its stdin
// stays open and unread, as that of a plugin that hangs. The stream in progress fails.
// A later call fails too, and nothing is written to the plugin, which would not read it.
func TestJSONLinesPluginThatIsGone(t *testing.T) {
	t.Parallel()

	coreEnd, pluginEnd := pipes()
	exit := make(chan struct{})
	var playing sync.WaitGroup
	playing.Go(func() {
		defer pluginEnd.Close() //nolint:errcheck // the pipes in memory close without an error
		requests := bufio.NewScanner(pluginEnd)
		for _, answer := range []string{exampleDescriptor, exampleIdentity, `{"id":3,"resource":{"ResourceId":"a"}}`} {
			if !requests.Scan() {
				return
			}
			_, _ = fmt.Fprintln(pluginEnd, answer) //nolint:errcheck // the core reads until this plugin's output ends
		}
		_ = pluginEnd.stopWriting() //nolint:errcheck // the pipes in memory close without an error
		<-exit
	})
	core, closer, err := jsonLines(t).Dial(coreEnd)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}
	opened, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}

	done := make(chan struct{})
	var calling sync.WaitGroup
	calling.Go(func() {
		defer close(done)
		got, err := collected(opened.Collect(t.Context(), plugin.Unit{CollectorId: "c"}))
		if len(got) != 1 || !errors.Is(err, plugin.ErrPluginGone) {
			t.Errorf("the stream gave %d records and %v, want 1 and the error of a plugin that is gone", len(got), err)
		}
		_, err = opened.Partitions(t.Context())
		if !errors.Is(err, plugin.ErrPluginGone) {
			t.Errorf("a call after the plugin's output ended gave %v, want the error of a plugin that is gone", err)
		}
	})
	select {
	case <-done:
	case <-time.After(patience):
		t.Errorf("waited %s for the calls on a plugin whose output had ended", patience)
	}
	close(exit)
	calling.Wait()
	if err := closer.Close(); err != nil {
		t.Errorf("hang up: %v", err)
	}
	playing.Wait()
}

// streamHeldOpen returns a provider whose stream yields one record, waits for its cancel
// and then for release. closed says whether the session has been closed.
func streamHeldOpen(release <-chan struct{}, closed *atomic.Bool) scripted {
	return exampleProvider(scriptedSession{
		collect: func(ctx context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
			if !yield(exampleInstance(), nil) {
				return
			}
			<-ctx.Done()
			<-release
		},
		closed: func() error { closed.Store(true); return nil },
	})
}

// TestJSONLinesPluginClosesNoSessionUnderAStream covers a close request that comes
// while a cancelled stream on the session is still ending: the provider's session is
// closed only when that stream has returned and its end line is written.
func TestJSONLinesPluginClosesNoSessionUnderAStream(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var closed atomic.Bool
		core := serve(t, streamHeldOpen(release, &closed))

		core.send(`{"id":1,"op":"open"}`)
		core.want(exampleIdentityWithID(1))
		core.send(`{"id":2,"op":"collect"}`)
		core.want(exampleResourceWithID(2))
		core.send(`{"id":2,"op":"cancel"}`)
		core.send(`{"id":3,"op":"close"}`)

		synctest.Wait()
		if closed.Load() {
			t.Error("the session was closed while a stream on it was still running")
		}
		close(release)
		core.want(`{"id":2,"end":true,"records":1}`, `{"id":3,"end":true,"records":0}`)
		if !closed.Load() {
			t.Error("the close request was answered, and the session was not closed")
		}
	})
}

// TestJSONLinesPluginHangUpWaitsForAStream covers a hang-up while a stream is running:
// the session the core left open is closed only when the stream has returned.
func TestJSONLinesPluginHangUpWaitsForAStream(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var closed atomic.Bool
		core := serve(t, streamHeldOpen(release, &closed))

		core.send(`{"id":1,"op":"open"}`)
		core.want(exampleIdentityWithID(1))
		core.send(`{"id":2,"op":"collect"}`)
		core.want(exampleResourceWithID(2))
		var hanging sync.WaitGroup
		var hangErr error
		hanging.Go(func() { hangErr = core.hangUp() })

		synctest.Wait()
		if closed.Load() {
			t.Error("the session was closed while a stream on it was still running")
		}
		close(release)
		hanging.Wait()
		if hangErr != nil || !closed.Load() {
			t.Errorf("the hang-up gave %v and closed the session: %t, want no error and a closed session", hangErr, closed.Load())
		}
	})
}

// TestJSONLinesPluginClosesTheSessionAfterALineItCannotRead covers a plugin's side that
// stops at a line it cannot read: it still closes the session the core left open.
func TestJSONLinesPluginClosesTheSessionAfterALineItCannotRead(t *testing.T) {
	t.Parallel()

	var closed atomic.Bool
	core := serve(t, exampleProvider(scriptedSession{closed: func() error { closed.Store(true); return nil }}))

	core.send(`{"id":1,"op":"open"}`)
	core.want(exampleIdentityWithID(1))
	core.send("not JSON")
	if err := core.hangUp(); err == nil {
		t.Error("the serving side stopped with no error after a line that is not JSON")
	}
	if !closed.Load() {
		t.Error("the session the core left open was not closed")
	}
}

// brokenInput is a plugin's end whose stdin fails.
type brokenInput struct {
	end

	failure error
}

func (b brokenInput) Read([]byte) (int, error) { return 0, b.failure }

// TestJSONLinesPluginReportsInputItCannotRead covers a plugin's stdin that fails with an
// error of its own, which is neither a long line nor a cut one: the serving side
// returns that error.
func TestJSONLinesPluginReportsInputItCannotRead(t *testing.T) {
	t.Parallel()

	errBroken := errors.New("the plugin's stdin broke")
	_, pluginEnd := pipes()

	err := jsonLines(t).Serve(exampleProvider(scriptedSession{}), brokenInput{end: pluginEnd, failure: errBroken})
	if !errors.Is(err, errBroken) {
		t.Errorf("the serving side stopped with %v, want the error of its stdin", err)
	}
}

// TestJSONLinesPluginLogsAFailureAfterACancel covers a request that the core cancelled
// and that then failed for a reason of its own: that reason is no cancellation, so the
// log holds it.
func TestJSONLinesPluginLogsAFailureAfterACancel(t *testing.T) {
	t.Parallel()

	core := serve(t, exampleProvider(scriptedSession{
		collect: func(ctx context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
			if !yield(exampleInstance(), nil) {
				return
			}
			<-ctx.Done()
			yield(nil, fmt.Errorf("a cause after the cancel: %w", plugin.ErrThrottled))
		},
	}))

	core.send(`{"id":1,"op":"open"}`)
	core.want(exampleIdentityWithID(1))
	core.send(`{"id":2,"op":"collect"}`)
	core.want(exampleResourceWithID(2))
	core.send(`{"id":2,"op":"cancel"}`)
	core.want(`{"id":2,"end":true,"error":"Throttled","records":1}`)
	if !strings.Contains(core.log.String(), "a cause after the cancel") {
		t.Errorf("the log does not hold the cause of the failure:\n%s", core.log)
	}
}

// untilCancelled is a session whose lists wait for the cancel of their request, or for
// the end of the test.
type untilCancelled struct {
	scriptedSession

	asked    chan<- struct{}
	testOver <-chan struct{}
}

func (s untilCancelled) wait(ctx context.Context) error {
	s.asked <- struct{}{}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.testOver:
		return nil
	}
}

func (s untilCancelled) Partitions(ctx context.Context) ([]plugin.Partition, error) {
	return nil, s.wait(ctx)
}

func (s untilCancelled) SubAccounts(ctx context.Context, _ plugin.Partition) ([]plugin.SubAccount, error) {
	return nil, s.wait(ctx)
}

func (s untilCancelled) Regions(ctx context.Context, _ plugin.SubAccount) ([]plugin.Region, error) {
	return nil, s.wait(ctx)
}

func (s untilCancelled) CheckPermissions(ctx context.Context, _ plugin.SubAccount) (plugin.PermissionCheck, error) {
	return plugin.PermissionCheck{}, s.wait(ctx)
}

// A plugin built before the contract had this call answers it as an op that it does not
// know, and the core gets the error that says so.
func TestJSONLinesPluginWithoutPermissionChecks(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		if op == "open" {
			write(identityLine, id)
			return
		}
		write(`{"id":%d,"end":true,"error":"Unsupported","records":0}`, id)
	})
	if _, err := played.open().CheckPermissions(within(t), plugin.SubAccount{}); !errors.Is(err, plugin.ErrUnsupported) {
		t.Errorf("CheckPermissions gave %v, want ErrUnsupported", err)
	}
}

// TestJSONLinesPluginCancelsAList covers a cancel for a request that lists: the provider
// gets a context that the cancel ends.
func TestJSONLinesPluginCancelsAList(t *testing.T) {
	t.Parallel()

	asked := make(chan struct{})
	testOver := make(chan struct{})
	core := serve(t, scripted{
		open: func(context.Context, map[string]string) (plugin.Session, error) {
			return untilCancelled{asked: asked, testOver: testOver}, nil
		},
	})
	// This runs before the hang-up that serve registered, so that a plugin's side that
	// failed the test can still stop.
	t.Cleanup(func() { close(testOver) })
	core.send(`{"id":1,"op":"open"}`)
	core.want(`{"id":1,"identity":{}}`)

	for id, op := range map[int]string{2: "partitions", 3: "subAccounts", 4: "regions", 5: "checkPermissions"} {
		core.send(fmt.Sprintf(`{"id":%d,"op":"%s"}`, id, op))
		select {
		case <-asked:
		case <-time.After(patience):
			t.Fatalf("waited %s for the provider to be asked for %s", patience, op)
		}
		core.send(fmt.Sprintf(`{"id":%d,"op":"cancel"}`, id))
		core.want(fmt.Sprintf(`{"id":%d,"end":true,"error":"Canceled","records":0}`, id))
	}
}

// TestJSONLinesSessionWhoseCloseFailed covers a close that the plugin answers with an
// error: the session is closed to the core all the same, since the plugin holds it no
// longer.
func TestJSONLinesSessionWhoseCloseFailed(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "close":
			write(`{"id":%d,"end":true,"error":"Unavailable","records":0}`, id)
		case "partitions":
			write(`{"id":%d,"partitions":[]}`, id)
		}
	})
	opened := played.open()

	if err := opened.Close(); !errors.Is(err, plugin.ErrUnavailable) {
		t.Fatalf("Close gave %v, want ErrUnavailable", err)
	}
	if _, err := opened.Partitions(within(t)); !errors.Is(err, plugin.ErrSessionClosed) {
		t.Errorf("Partitions after the failed close gave %v, want the error of a closed session", err)
	}
}

// TestJSONLinesPluginStopsAStreamItCannotWrite covers a record line that cannot be
// written: the stream ends there, and the provider is not asked for more.
func TestJSONLinesPluginStopsAStreamItCannotWrite(t *testing.T) {
	t.Parallel()

	returned := make(chan struct{})
	testOver := make(chan struct{})
	core := serve(t, exampleProvider(scriptedSession{
		collect: func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
			defer close(returned)
			for yield(exampleInstance(), nil) {
				select {
				case <-testOver:
					return
				default:
				}
			}
		},
	}))
	// This runs before the hang-up that serve registered, so that a plugin's side that
	// failed the test can still stop.
	t.Cleanup(func() { close(testOver) })

	core.send(`{"id":1,"op":"open"}`)
	core.want(exampleIdentityWithID(1))
	core.send(`{"id":2,"op":"collect"}`)
	core.want(exampleResourceWithID(2))
	if err := core.pipes.stopReading(); err != nil {
		t.Fatalf("stop reading the plugin's output: %v", err)
	}

	select {
	case <-returned:
	case <-time.After(patience):
		t.Errorf("waited %s for the stream to end after a record line could not be written", patience)
	}
}

// oneAtATime is a pipe end that notices two writes at once.
type oneAtATime struct {
	end

	writing    atomic.Bool
	overlapped atomic.Bool
}

func (o *oneAtATime) Write(p []byte) (int, error) {
	if !o.writing.CompareAndSwap(false, true) {
		o.overlapped.Store(true)
	}
	defer o.writing.Store(false)
	// A second writer gets its chance here, before the pipe takes the line.
	runtime.Gosched()
	return o.end.Write(p)
}

// TestJSONLinesWritesOneLineAtATime covers "Requests are multiplexed by `id`" on a
// writer that does not order its own writes: neither side writes two lines at once.
func TestJSONLinesWritesOneLineAtATime(t *testing.T) {
	t.Parallel()

	const streams, perStream = 8, 200
	coreEnd, pluginEnd := pipes()
	coreWrites, pluginWrites := &oneAtATime{end: coreEnd}, &oneAtATime{end: pluginEnd}
	transport := jsonLines(t)
	var serving sync.WaitGroup
	serving.Go(func() {
		//nolint:errcheck // the test is about the writes, and the suite covers what Serve returns
		_ = transport.Serve(exampleProvider(scriptedSession{
			collect: func(_ context.Context, _ plugin.Unit, yield func(plugin.Record, error) bool) {
				for range perStream {
					if !yield(exampleInstance(), nil) {
						return
					}
				}
				yield(plugin.Complete{}, nil)
			},
		}), pluginWrites)
	})
	core, closer, err := transport.Dial(coreWrites)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}
	opened, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}

	var reading sync.WaitGroup
	for range streams {
		reading.Go(func() {
			got, err := collected(opened.Collect(within(t), plugin.Unit{CollectorId: "c"}))
			if err != nil || len(got) != perStream+1 {
				t.Errorf("a stream gave %d records and %v, want %d and the claim", len(got), err, perStream)
			}
		})
	}
	reading.Wait()
	if err := closer.Close(); err != nil {
		t.Errorf("hang up: %v", err)
	}
	serving.Wait()

	if coreWrites.overlapped.Load() {
		t.Error("the core's side wrote two lines at once")
	}
	if pluginWrites.overlapped.Load() {
		t.Error("the plugin's side wrote two lines at once")
	}
}

// TestJSONLinesHangUpTwice covers a second hang-up: it closes nothing again and returns
// no error.
func TestJSONLinesHangUpTwice(t *testing.T) {
	t.Parallel()

	coreEnd, pluginEnd := pipes()
	var closes atomic.Int32
	closeStdin := coreEnd.closing
	coreEnd.closing = func() error {
		closes.Add(1)
		return closeStdin()
	}
	transport := jsonLines(t)
	var serving sync.WaitGroup
	serving.Go(func() {
		_ = transport.Serve(exampleProvider(scriptedSession{}), pluginEnd) //nolint:errcheck // the suite covers what Serve returns
	})
	_, closer, err := transport.Dial(coreEnd)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}

	for range 2 {
		if err := closer.Close(); err != nil {
			t.Errorf("hang up: %v", err)
		}
	}
	serving.Wait()
	if got := closes.Load(); got != 1 {
		t.Errorf("two hang-ups closed the pipe to the plugin %d times, want once", got)
	}
}

// TestJSONLinesHangUpEndsACallAtOnce covers a call that is waiting when the core hangs
// up: it ends then, and not only when the plugin has closed its output.
func TestJSONLinesHangUpEndsACallAtOnce(t *testing.T) {
	t.Parallel()

	coreEnd, pluginEnd := pipes()
	asked := make(chan struct{})
	exit := make(chan struct{})
	var playing sync.WaitGroup
	playing.Go(func() {
		defer pluginEnd.Close() //nolint:errcheck // the pipes in memory close without an error
		requests := bufio.NewScanner(pluginEnd)
		for _, answer := range []string{exampleDescriptor, exampleIdentity} {
			if !requests.Scan() {
				return
			}
			_, _ = fmt.Fprintln(pluginEnd, answer) //nolint:errcheck // the core reads until this plugin closes
		}
		// The third request gets no answer, and the plugin outlives the hang-up.
		if requests.Scan() {
			close(asked)
		}
		<-exit
	})

	core, closer, err := jsonLines(t).Dial(coreEnd)
	if err != nil {
		t.Fatalf("dial the plugin: %v", err)
	}
	opened, err := core.Open(t.Context(), nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}
	called := make(chan error, 1)
	var waiting sync.WaitGroup
	waiting.Go(func() {
		_, err := opened.Partitions(t.Context())
		called <- err
	})
	select {
	case <-asked:
	case <-time.After(patience):
		t.Fatalf("waited %s for the request to reach the plugin", patience)
	}

	waiting.Go(func() {
		if err := closer.Close(); err != nil {
			t.Errorf("hang up: %v", err)
		}
	})
	select {
	case err := <-called:
		if plugin.ErrorCode(err) != "Internal" {
			t.Errorf("the call that was waiting at the hang-up gave %v, want an error of code Internal", err)
		}
	case <-time.After(patience):
		t.Errorf("waited %s for the call to end after the hang-up, while the plugin had not exited", patience)
	}
	close(exit)
	waiting.Wait()
	playing.Wait()
}

// TestJSONLinesCancel covers "Cancelling ends it at once on the core side, and late
// records are dropped": the core writes a cancel for the request, the lines that still
// come for it reach nobody, and the next request is answered as usual.
func TestJSONLinesCancel(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "collect":
			write(`{"id":%d,"resource":{"ResourceId":"r-1"}}`, id)
		case "cancel":
			write(`{"id":%d,"resource":{"ResourceId":"late"}}`, id)
			write(`{"id":%d,"end":true,"error":"Canceled","records":2}`, id)
		case "partitions":
			write(`{"id":%d,"partitions":[{"PartitionId":"aws"}]}`, id)
		}
	})
	opened := played.open()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var got []plugin.Record
	var ended error
	for record, err := range opened.Collect(ctx, plugin.Unit{CollectorId: "c"}) {
		if err != nil {
			ended = err
			break
		}
		got = append(got, record)
		cancel()
	}
	if len(got) != 1 || !errors.Is(ended, context.Canceled) {
		t.Errorf("the cancelled stream gave %d records and ended with %v, want one record and context.Canceled", len(got), ended)
	}

	partitions, err := opened.Partitions(t.Context())
	if err != nil || len(partitions) != 1 {
		t.Errorf("after the cancel, Partitions gave %v and %v, want one partition", partitions, err)
	}
	if wrote := played.wrote(); !slices.Contains(wrote, `{"id":3,"op":"cancel"}`) {
		t.Errorf("the core wrote no cancel for request 3:\n%s", strings.Join(wrote, "\n"))
	}
}

// TestJSONLinesBrokenProtocol covers a plugin that writes a line the wire's rules do not
// allow: the open request fails, and so does every later one.
func TestJSONLinesBrokenProtocol(t *testing.T) {
	t.Parallel()

	const overTheCap = "a line one byte over the cap"
	cases := map[string]string{
		"a line that is not JSON":              `this is no JSON`,
		"a line for a request that is unknown": `{"id":99,"resource":{"ResourceId":"r"}}`,
		"an empty line":                        ``,
		overTheCap:                             lineOfLength(plugin.MaxRecordBytes + 1024 + 1),
	}

	for name, line := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
				switch op {
				case "open":
					write(identityLine, id)
				case "collect":
					write("%s", line)
				}
			})
			opened := played.open()

			got, err := collected(opened.Collect(within(t), plugin.Unit{CollectorId: "c"}))
			if len(got) != 0 || !isBroken(err) {
				t.Errorf("the stream gave %d records and %v, want no record and an error of code Internal", len(got), err)
			}
			if name == overTheCap && !errors.Is(err, plugin.ErrLineTooLong) {
				t.Errorf("the stream ended with %v, want the reader's own error for a line too long", err)
			}
			if _, err := opened.Partitions(within(t)); !isBroken(err) {
				t.Errorf("a later request gave %v, want an error of code Internal", err)
			}
		})
	}
}

// TestJSONLinesLongestLine covers the cap on a line: MaxRecordBytes and an allowance of
// 1 KiB for the envelope, without the line end. A line of that length is read.
func TestJSONLinesLongestLine(t *testing.T) {
	t.Parallel()

	played := dial(t, func(id int, op, _ string, write func(string, ...any), _ func()) {
		switch op {
		case "open":
			write(identityLine, id)
		case "collect":
			write("%s", lineOfLength(plugin.MaxRecordBytes+1024))
			write(`{"id":%d,"end":true,"complete":true,"records":1}`, id)
		}
	})

	got, err := collected(played.open().Collect(within(t), plugin.Unit{CollectorId: "c"}))
	if err != nil || len(got) != 2 {
		t.Errorf("the stream gave %d records and %v, want the record and the claim", len(got), err)
	}
}

// lineOfLength returns a record line for the request with the id 3, which is the first
// collect of a test that has opened a session. The line is length bytes long.
func lineOfLength(length int) string {
	const head, tail = `{"id":3,"resource":{"ResourceId":"`, `"}}`
	return head + strings.Repeat("a", length-len(head)-len(tail)) + tail
}
