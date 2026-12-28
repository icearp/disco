package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"sync"
	"sync/atomic"
)

// errPluginGone is the error of a request that was open when the plugin's output ended.
var errPluginGone = errors.New("the plugin closed its output")

// errSessionClosed is the error of a call on a session that the core has closed. The
// wire names no session, so without it such a call would reach whatever session the
// plugin has open by then.
var errSessionClosed = errors.New("the session is closed")

// Dial returns the plugin at the other end of rw as a Provider. It reads the plugin's
// descriptor before it returns.
//
// Closing the returned Closer hangs up: it ends every open call and stream with an
// error, closes rw, and waits until the plugin's output has ended. Until then it reads
// that output on, so that the plugin can finish what it is writing. That needs an rw
// whose Close closes the plugin's stdin and leaves the plugin's output readable.
//
// A line that breaks the protocol ends the reading at once, and every call fails from
// then on. The plugin is then for its host to stop.
//
// All answers come down one pipe, in the plugin's order. While a caller holds a record
// of a stream and does not read on, the stream's next line blocks the pipe once the
// plugin has written it, and no other call gets its answer. So a caller must not,
// between two reads of a stream, wait for anything that needs another answer of this
// plugin: a call made inside the loop over a stream may never return.
func (jsonLines) Dial(rw io.ReadWriteCloser) (Provider, io.Closer, error) {
	client := &jsonlClient{
		rw:      rw,
		out:     lineWriter{to: rw},
		open:    map[int32]*call{},
		hungUp:  make(chan struct{}),
		stopped: make(chan struct{}),
	}
	client.reader.Go(client.read)

	described, err := client.ask(context.Background(), request{Op: opDescribe})
	if err == nil && described.Descriptor == nil {
		err = fmt.Errorf("%w: the answer to describe has no descriptor", errProtocol)
	}
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("describe the plugin: %w", err), client.Close())
	}
	client.descriptor = *described.Descriptor
	return client, client, nil
}

type jsonlClient struct {
	rw         io.ReadWriteCloser
	out        lineWriter
	reader     sync.WaitGroup
	descriptor Descriptor

	// hungUp is closed by Close. stopped is closed when the reading has ended, and
	// failure then says why.
	hungUp  chan struct{}
	stopped chan struct{}

	// mu guards the fields below.
	mu      sync.Mutex
	closed  bool
	failure error
	lastID  int32
	open    map[int32]*call
}

// call is one request that the plugin has not finished answering.
type call struct {
	id int32

	// lines carries the request's answer lines from the reader to the caller.
	lines chan answer

	// left is closed when the caller listens no more. The reader then drops the lines.
	left chan struct{}

	// single marks a request whose first line is its last.
	single bool
}

func (c *jsonlClient) Descriptor() Descriptor { return c.descriptor }

func (c *jsonlClient) Open(ctx context.Context, opts map[string]string) (Session, error) {
	opened, err := c.ask(ctx, request{Op: opOpen, Options: opts})
	if err != nil {
		return nil, err
	}
	if opened.Identity == nil {
		return nil, fmt.Errorf("%w: the answer to open has no identity", errProtocol)
	}
	return &jsonlSession{client: c, identity: *opened.Identity}, nil
}

func (c *jsonlClient) Close() error {
	c.mu.Lock()
	first := !c.closed
	if first {
		c.closed = true
		close(c.hungUp)
	}
	c.mu.Unlock()

	var err error
	if first {
		err = c.rw.Close()
	}
	c.reader.Wait()
	if err != nil {
		return fmt.Errorf("close the pipes to the plugin: %w", err)
	}
	return nil
}

// read routes the plugin's lines to their requests until the plugin's output ends, or
// until a line breaks the protocol.
func (c *jsonlClient) read() {
	lines := newLineScanner(c.rw)
	for lines.Scan() {
		if err := c.route(lines.Bytes()); err != nil {
			c.stop(err)
			return
		}
	}
	if err := scanError(lines); err != nil {
		c.stop(fmt.Errorf("%w: read the plugin's output: %w", errProtocol, err))
		return
	}
	c.stop(errPluginGone)
}

// stop records why the reading ended.
func (c *jsonlClient) stop(reason error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failure = reason
	close(c.stopped)
}

func (c *jsonlClient) stopReason() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failure
}

// route hands one line to the request it answers. A line is dropped when its caller has
// left, and after a hang-up.
func (c *jsonlClient) route(line []byte) error {
	var a answer
	if err := json.Unmarshal(line, &a); err != nil {
		return fmt.Errorf("%w: a line that is not an answer: %w", errProtocol, err)
	}
	to, isOpen := c.take(a)
	if !isOpen {
		return fmt.Errorf("%w: a line for request %d, which is not open", errProtocol, a.Id)
	}
	select {
	case to.lines <- a:
	case <-to.left:
	case <-c.hungUp:
	}
	return nil
}

// readingEnded reports whether the reading of the plugin's output has ended.
func (c *jsonlClient) readingEnded() bool {
	select {
	case <-c.stopped:
		return true
	default:
		return false
	}
}

// take finds the open request a line answers, and forgets the request at its last line.
func (c *jsonlClient) take(a answer) (*call, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	to, isOpen := c.open[a.Id]
	if isOpen && (a.End || to.single) {
		delete(c.open, a.Id)
	}
	return to, isOpen
}

// start sends a request and returns the call that will get its answer lines. After a
// hang-up the pipe to the plugin is closed, and the write fails.
func (c *jsonlClient) start(req request, single bool) (*call, error) {
	c.mu.Lock()
	if c.failure != nil {
		defer c.mu.Unlock()
		return nil, c.failure
	}
	c.lastID++
	req.Id = c.lastID
	started := &call{id: req.Id, lines: make(chan answer), left: make(chan struct{}), single: single}
	c.open[req.Id] = started
	c.mu.Unlock()

	if err := c.out.write(req); err != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.open, req.Id)
		return nil, fmt.Errorf("send the request %s to the plugin: %w", req.Op, err)
	}
	return started, nil
}

// next waits for the next line of a call. A cancelled context comes before a line that
// is ready.
func (c *jsonlClient) next(ctx context.Context, from *call) (answer, error) {
	if err := ctx.Err(); err != nil {
		return answer{}, err //nolint:wrapcheck // the caller's own cancellation, unchanged
	}
	select {
	case line := <-from.lines:
		return line, nil
	case <-ctx.Done():
		return answer{}, ctx.Err() //nolint:wrapcheck // the caller's own cancellation, unchanged
	case <-c.hungUp:
		return answer{}, errHungUp
	case <-c.stopped:
		return answer{}, c.stopReason()
	}
}

// leave ends the caller's part in a call. A call that the plugin has not ended is
// cancelled, and the reader drops what still arrives for it.
func (c *jsonlClient) leave(left *call, ended bool) {
	close(left.left)
	if ended || c.readingEnded() {
		return
	}
	// A cancel that cannot be written means the pipe to the plugin is broken, and the
	// reader reports that when the plugin's output ends.
	_ = c.out.write(request{Id: left.id, Op: opCancel}) //nolint:errcheck // see above
}

// ask sends a request that has one answer and waits for it.
func (c *jsonlClient) ask(ctx context.Context, req request) (answer, error) {
	asked, err := c.start(req, true)
	if err != nil {
		return answer{}, err
	}
	answered, err := c.next(ctx, asked)
	c.leave(asked, err == nil)
	if err != nil {
		return answer{}, err
	}
	if answered.Error != "" {
		return answer{}, errorOfCode(answered.Error)
	}
	return answered, nil
}

type jsonlSession struct {
	client   *jsonlClient
	identity Identity

	// closed is set by Close. Every later call fails on the core's side.
	closed atomic.Bool
}

func (s *jsonlSession) Identity() Identity { return s.identity }

// ask sends a request of this session, unless the session is closed.
func (s *jsonlSession) ask(ctx context.Context, req request) (answer, error) {
	if s.closed.Load() {
		return answer{}, errSessionClosed
	}
	return s.client.ask(ctx, req)
}

func (s *jsonlSession) Partitions(ctx context.Context) ([]Partition, error) {
	listed, err := s.ask(ctx, request{Op: opPartitions})
	return listed.Partitions, answeredWith(opPartitions, listed.Partitions != nil, err)
}

func (s *jsonlSession) SubAccounts(ctx context.Context, p Partition) ([]SubAccount, error) {
	listed, err := s.ask(ctx, request{Op: opSubAccounts, Partition: p})
	return listed.SubAccounts, answeredWith(opSubAccounts, listed.SubAccounts != nil, err)
}

func (s *jsonlSession) Regions(ctx context.Context, a SubAccount) ([]Region, error) {
	listed, err := s.ask(ctx, request{Op: opRegions, SubAccount: a})
	return listed.Regions, answeredWith(opRegions, listed.Regions != nil, err)
}

func (s *jsonlSession) CheckPermissions(ctx context.Context, a SubAccount) (PermissionCheck, error) {
	checked, err := s.ask(ctx, request{Op: opCheckPermissions, SubAccount: a})
	if err = answeredWith(opCheckPermissions, checked.PermissionCheck != nil, err); err != nil {
		return PermissionCheck{}, err
	}
	return *checked.PermissionCheck, nil
}

func (s *jsonlSession) Close() error {
	if s.closed.Swap(true) {
		return errSessionClosed
	}
	closed, err := s.client.ask(context.Background(), request{Op: opClose})
	return answeredWith(opClose, closed.End, err)
}

// answeredWith returns the error of a request with one answer: the request's own, or
// one for an answer line that lacks what the op is answered with. A list with nothing in
// it travels as an empty list, so a line with no list is no answer to a list request.
func answeredWith(op string, hasAnswer bool, err error) error {
	if err != nil {
		return err
	}
	if !hasAnswer {
		return fmt.Errorf("%w: the answer to %s lacks what that op is answered with", errProtocol, op)
	}
	return nil
}

func (s *jsonlSession) Collect(ctx context.Context, u Unit) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		if s.closed.Load() {
			yield(nil, errSessionClosed)
			return
		}
		stream, err := s.client.start(request{Op: opCollect, Unit: u}, false)
		if err != nil {
			yield(nil, err)
			return
		}
		ended := s.client.deliver(ctx, stream, yield)
		s.client.leave(stream, ended)
	}
}

// deliver hands the lines of a stream to the core as records, up to the end line, an
// error or the point where the core stops reading. It reports whether the end line came.
func (c *jsonlClient) deliver(ctx context.Context, stream *call, yield func(Record, error) bool) (ended bool) {
	var received int32
	for {
		line, err := c.next(ctx, stream)
		if err != nil {
			yield(nil, err)
			return false
		}
		if line.End {
			yieldEnd(line, received, yield)
			return true
		}
		record, err := recordOn(line)
		if err != nil {
			yield(nil, err)
			return false
		}
		received++
		if !yield(record, nil) {
			return false
		}
	}
}

// recordOn returns the record that a line of a stream carries.
func recordOn(line answer) (Record, error) {
	switch {
	case line.Resource != nil:
		return *line.Resource, nil
	case line.Quota != nil:
		return *line.Quota, nil
	default:
		return nil, fmt.Errorf("%w: a line of a stream with no record the core knows", errProtocol)
	}
}

// yieldEnd gives the core what an end line says: an error, the complete claim, or
// nothing for a stream that ended with neither. A record count that differs from the
// number of records that arrived is an error, whatever else the line says.
func yieldEnd(end answer, received int32, yield func(Record, error) bool) {
	switch {
	case end.Records == nil:
		yield(nil, fmt.Errorf("%w: the end line has no count, and %d arrived", ErrRecordCount, received))
	case *end.Records != received:
		yield(nil, fmt.Errorf("%w: the end line says %d, and %d arrived", ErrRecordCount, *end.Records, received))
	case end.Error != "":
		yield(nil, errorOfCode(end.Error))
	case end.Complete:
		yield(Complete{}, nil)
	}
}
