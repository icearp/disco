package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
)

// errNoSession answers a request that needs a session when none is open.
var errNoSession = errors.New("no session is open")

// errSessionOpen answers an open request while a session is open or opening: one plugin
// process holds one session at a time.
var errSessionOpen = errors.New("a session is already open or opening")

// Serve answers the core's requests on rw until the core hangs up, which it does by
// closing its end. Serve then cancels the requests that are still running, waits for
// them, closes the session the core left open and closes rw.
//
// The wire carries only the code of an error. Serve writes the error itself to the
// default logger of log/slog, which a plugin leaves on stderr.
func (t jsonLines) Serve(p Provider, rw io.ReadWriteCloser) error {
	server := &jsonlServer{
		provider: p,
		out:      lineWriter{to: rw},
		log:      t.logger(),
		running:  map[int32]context.CancelFunc{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	readErr := server.read(ctx, rw)
	cancel()
	server.handlers.Wait()

	var sessionErr error
	if left := server.takeSession(); left != nil {
		sessionErr = left.session.Close()
	}
	return errors.Join(readErr, sessionErr, rw.Close())
}

type jsonlServer struct {
	provider Provider
	out      lineWriter
	log      *slog.Logger
	handlers sync.WaitGroup

	// mu guards the fields below. It is never held across a call to the provider, so
	// the goroutine that reads the requests never waits for the provider.
	mu sync.Mutex

	// running holds the cancel function of each request in progress.
	running map[int32]context.CancelFunc

	// session is the open session, opening says that an open request is at the
	// provider, and openedBy is the id of the open request that made the session.
	session  *served
	opening  bool
	openedBy int32
}

// served is a session of the provider with the requests that are using it. The session
// is closed only when they have ended: a provider must not have its session closed
// under a stream that is still running.
type served struct {
	session  Session
	requests sync.WaitGroup
}

// close waits for the requests that use the session, and closes it. Its caller has
// taken the session away, so no new request can come to use it.
func (v *served) close() error {
	v.requests.Wait()
	return v.session.Close() //nolint:wrapcheck // the provider's error keeps its code, and the log gets it whole
}

// read starts a handler for each request line until the core hangs up. A line it cannot
// read ends it with an error.
func (s *jsonlServer) read(ctx context.Context, from io.Reader) error {
	lines := newLineScanner(from)
	for lines.Scan() {
		var req request
		if err := json.Unmarshal(lines.Bytes(), &req); err != nil {
			return fmt.Errorf("%w: a request line that is not a request: %w", errProtocol, err)
		}
		if req.Op == "" {
			return fmt.Errorf("%w: a request line with no op", errProtocol)
		}
		s.accept(ctx, req)
	}
	if err := scanError(lines); err != nil {
		return fmt.Errorf("read the core's requests: %w", err)
	}
	return nil
}

func (s *jsonlServer) accept(ctx context.Context, req request) {
	if req.Op == opCancel {
		s.cancel(req.Id)
		return
	}
	ctx, stop := context.WithCancel(ctx)
	s.mu.Lock()
	s.running[req.Id] = stop
	s.mu.Unlock()
	s.handlers.Go(func() {
		s.handle(ctx, req)
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.running, req.Id)
		stop()
	})
}

// cancel stops the request of an id. A request that has ended has nothing left to stop,
// with one exception: an open that ended with a session. The core cancels an open only
// when it did not get that session, so nobody but this side can close it.
//
// The session is taken away before cancel returns, so the next request finds none. It
// is closed on a goroutine of its own.
func (s *jsonlServer) cancel(id int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if stop, isRunning := s.running[id]; isRunning {
		stop()
	}
	if s.session == nil || s.openedBy != id {
		return
	}
	abandoned := s.session
	s.session = nil
	s.handlers.Go(func() { s.closeAbandoned(id, abandoned) })
}

// closeAbandoned closes the session of an open that the core cancelled.
func (s *jsonlServer) closeAbandoned(id int32, abandoned *served) {
	if err := abandoned.close(); err != nil {
		s.log.Error("the session of a cancelled open could not be closed", "id", id, "error", err)
	}
}

func (s *jsonlServer) handle(ctx context.Context, req request) {
	switch req.Op {
	case opDescribe:
		descriptor := s.provider.Descriptor()
		s.answer(ctx, req, answer{Descriptor: &descriptor}, nil)
	case opOpen:
		identity, err := s.open(ctx, req)
		s.answer(ctx, req, answer{Identity: &identity}, err)
	case opPartitions, opSubAccounts, opRegions, opCheckPermissions, opCollect:
		s.onSession(ctx, req)
	case opClose:
		s.answer(ctx, req, answer{End: true}, s.closeSession())
	default:
		s.answer(ctx, req, answer{}, fmt.Errorf("%w: the op %q", ErrUnsupported, req.Op))
	}
}

// answer writes the one answer of a request, or an end line with the code of failure.
// An end line of such a request carries a record count of zero, as every end line
// carries a count.
func (s *jsonlServer) answer(ctx context.Context, req request, a answer, failure error) {
	if failure != nil {
		s.logFailure(ctx, req, failure)
		a = answer{End: true, Error: ErrorCode(failure)}
	}
	if a.End {
		a.Records = new(int32)
	}
	a.Id = req.Id
	s.send(req, a)
}

// send writes an answer line, and logs a write that fails, since nobody is left to
// answer. A plugin in a process of its own does not get that far when the core has
// closed the plugin's stdout: Go ends a program that writes to a closed stdout with
// SIGPIPE.
func (s *jsonlServer) send(req request, a answer) {
	if err := s.out.write(a); err != nil {
		s.log.Error("an answer to the core could not be written", "id", req.Id, "op", req.Op, "error", err)
	}
}

// logFailure writes the cause of a failed request to the log, because the wire carries
// only its code. A request that the core cancelled, and that ended with a cancellation,
// has no cause but that cancel. A cancellation that the provider reports while its
// context is live is a cause of the provider's own, and is written.
func (s *jsonlServer) logFailure(ctx context.Context, req request, failure error) {
	if ctx.Err() != nil && errors.Is(failure, context.Canceled) {
		return
	}
	s.log.Error("a request of the core failed", "id", req.Id, "op", req.Op, "error", failure)
}

// open opens the one session. An open that the core cancelled keeps no session: the
// cancel and the end of the open are ordered by mu, so that one of the two closes it.
func (s *jsonlServer) open(ctx context.Context, req request) (Identity, error) {
	s.mu.Lock()
	if s.session != nil || s.opening {
		s.mu.Unlock()
		return Identity{}, errSessionOpen
	}
	s.opening = true
	s.mu.Unlock()

	opened, err := s.provider.Open(ctx, req.Options)

	s.mu.Lock()
	s.opening = false
	cancelled := err == nil && ctx.Err() != nil
	if err == nil && !cancelled {
		s.session, s.openedBy = &served{session: opened}, req.Id
	}
	s.mu.Unlock()

	if err != nil {
		return Identity{}, err //nolint:wrapcheck // the provider's error keeps its code, and the log gets it whole
	}
	if cancelled {
		// The core has cancelled this open and will not get the session.
		s.closeAbandoned(req.Id, &served{session: opened})
		return Identity{}, ctx.Err() //nolint:wrapcheck // the cancellation is the whole cause
	}
	return opened.Identity(), nil
}

// takeSession returns the open session, if there is one, and leaves none.
func (s *jsonlServer) takeSession() *served {
	s.mu.Lock()
	defer s.mu.Unlock()

	taken := s.session
	s.session = nil
	return taken
}

func (s *jsonlServer) closeSession() error {
	closing := s.takeSession()
	if closing == nil {
		return errNoSession
	}
	return closing.close()
}

// use returns the open session for one request. The request says requests.Done on it
// when it has ended, its last line included.
func (s *jsonlServer) use() (*served, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.session == nil {
		return nil, errNoSession
	}
	s.session.requests.Add(1)
	return s.session, nil
}

// onSession answers a request that needs the open session.
func (s *jsonlServer) onSession(ctx context.Context, req request) {
	used, err := s.use()
	if err != nil {
		s.answer(ctx, req, answer{}, err)
		return
	}
	defer used.requests.Done()

	if req.Op == opCollect {
		s.collect(ctx, req, used.session)
		return
	}
	answered, err := ask(ctx, req, used.session)
	s.answer(ctx, req, answered, err)
}

// ask answers the requests that have one answer from the session. A list with nothing in
// it travels as an empty list.
func ask(ctx context.Context, req request, session Session) (answer, error) {
	switch req.Op {
	case opPartitions:
		partitions, err := session.Partitions(ctx)
		return answer{Partitions: orEmpty(partitions)}, err //nolint:wrapcheck // the provider's error keeps its code
	case opSubAccounts:
		subAccounts, err := session.SubAccounts(ctx, req.Partition)
		return answer{SubAccounts: orEmpty(subAccounts)}, err //nolint:wrapcheck // the provider's error keeps its code
	case opCheckPermissions:
		check, err := session.CheckPermissions(ctx, req.SubAccount)
		return answer{PermissionCheck: &check}, err //nolint:wrapcheck // the provider's error keeps its code
	default:
		regions, err := session.Regions(ctx, req.SubAccount)
		return answer{Regions: orEmpty(regions)}, err //nolint:wrapcheck // the provider's error keeps its code
	}
}

func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// collect streams one unit: a line for each record, then the end line with the complete
// claim or the error code, and the number of record lines.
func (s *jsonlServer) collect(ctx context.Context, req request, session Session) {
	var sent int32
	complete, err := forward(session.Collect(ctx, req.Unit), func(record Record, encoded []byte) error {
		// A provider that ignores its context stops here, at its next record.
		if err := ctx.Err(); err != nil {
			return err //nolint:wrapcheck // the cancellation is the whole cause
		}
		if err := s.out.writeRecord(req.Id, wireKey(record), encoded); err != nil {
			return err
		}
		sent++
		return nil
	})
	if err != nil {
		s.logFailure(ctx, req, err)
	}
	s.send(req, answer{Id: req.Id, End: true, Complete: complete, Error: ErrorCode(err), Records: &sent})
}
