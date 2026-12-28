package plugin

import (
	"context"
	"errors"
	"io"
	"iter"
	"sync"
)

// errHungUp is the error of a call or a stream that the closing of the transport ended.
var errHungUp = errors.New("the transport was closed")

// InProcess returns p as the core sees a provider through a transport, with no pipe in
// between. Each record is encoded and decoded as on a wire, so the core's copy shares
// no memory with the provider's. Records arrive in order, a stream ends once, an error
// arrives as the contract's error of the same code, and the cap on a record's size
// applies. The answers of the other calls are passed on as they are.
//
// Closing the returned Closer hangs up: it cancels every stream that is open, waits
// until p has returned from each, and makes every later call fail. It does not close a
// session that the core left open. The returned Provider is safe for use by several
// goroutines when p is.
func InProcess(p Provider) (Provider, io.Closer) {
	link := &inProcess{served: p, hungUp: make(chan struct{})}
	return link, link
}

type inProcess struct {
	served Provider

	// hungUp is closed by Close.
	hungUp chan struct{}

	// mu guards closed, and keeps a stream from starting while Close waits.
	mu       sync.Mutex
	closed   bool
	producer sync.WaitGroup
}

func (link *inProcess) Descriptor() Descriptor { return link.served.Descriptor() }

func (link *inProcess) Open(ctx context.Context, opts map[string]string) (Session, error) {
	if link.isHungUp() {
		return nil, errHungUp
	}
	opened, err := link.served.Open(ctx, opts)
	if err != nil {
		return nil, acrossTransport(err)
	}
	return &inProcessSession{link: link, served: opened}, nil
}

func (link *inProcess) Close() error {
	link.mu.Lock()
	if !link.closed {
		link.closed = true
		close(link.hungUp)
	}
	link.mu.Unlock()
	link.producer.Wait()
	return nil
}

func (link *inProcess) isHungUp() bool {
	link.mu.Lock()
	defer link.mu.Unlock()
	return link.closed
}

// start runs the provider's side of a stream on goroutines that Close waits for. It
// reports false, and starts nothing, after a hang-up.
func (link *inProcess) start(run ...func()) bool {
	link.mu.Lock()
	defer link.mu.Unlock()
	if link.closed {
		return false
	}
	for _, one := range run {
		link.producer.Go(one)
	}
	return true
}

type inProcessSession struct {
	link   *inProcess
	served Session
}

func (s *inProcessSession) Identity() Identity { return s.served.Identity() }

func (s *inProcessSession) Partitions(ctx context.Context) ([]Partition, error) {
	if s.link.isHungUp() {
		return nil, errHungUp
	}
	partitions, err := s.served.Partitions(ctx)
	return partitions, acrossTransport(err)
}

func (s *inProcessSession) SubAccounts(ctx context.Context, p Partition) ([]SubAccount, error) {
	if s.link.isHungUp() {
		return nil, errHungUp
	}
	subAccounts, err := s.served.SubAccounts(ctx, p)
	return subAccounts, acrossTransport(err)
}

func (s *inProcessSession) Regions(ctx context.Context, a SubAccount) ([]Region, error) {
	if s.link.isHungUp() {
		return nil, errHungUp
	}
	regions, err := s.served.Regions(ctx, a)
	return regions, acrossTransport(err)
}

func (s *inProcessSession) CheckPermissions(ctx context.Context, a SubAccount) (PermissionCheck, error) {
	if s.link.isHungUp() {
		return PermissionCheck{}, errHungUp
	}
	check, err := s.served.CheckPermissions(ctx, a)
	if err != nil {
		return PermissionCheck{}, acrossTransport(err)
	}
	return check, nil
}

func (s *inProcessSession) Close() error {
	if s.link.isHungUp() {
		return errHungUp
	}
	return acrossTransport(s.served.Close())
}

// stream is one stream on its way from the provider's side to the core's side.
type stream struct {
	// records carries the resources and quotas. The provider's side closes it when the
	// stream has ended.
	records chan Record

	// complete and err say how the stream ended. They are set before records is closed
	// and read after.
	complete bool
	err      error

	// left is closed when the core's side stops reading.
	left chan struct{}
}

func (s *inProcessSession) Collect(ctx context.Context, u Unit) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		served, cancel := context.WithCancel(ctx)
		defer cancel()
		one := &stream{records: make(chan Record), left: make(chan struct{})}
		defer close(one.left)

		started := s.link.start(
			func() { s.produce(served, u, one) },
			// A hang-up has to stop the provider even while the core's side is not
			// reading.
			func() {
				select {
				case <-s.link.hungUp:
					cancel()
				case <-one.left:
				}
			},
		)
		if !started {
			yield(nil, errHungUp)
			return
		}
		one.deliver(ctx, yield)
	}
}

// deliver hands the stream to the core's side: each record, then the claim or the error
// that ended it. A cancelled context ends it at once, and what the provider yields after
// that is not delivered.
func (one *stream) deliver(ctx context.Context, yield func(Record, error) bool) {
	for {
		if err := ctx.Err(); err != nil {
			yield(nil, err)
			return
		}
		select {
		case <-ctx.Done():
		case record, open := <-one.records:
			if !open {
				one.deliverEnd(yield)
				return
			}
			if !yield(record, nil) {
				return
			}
		}
	}
}

func (one *stream) deliverEnd(yield func(Record, error) bool) {
	switch {
	case one.err != nil:
		yield(nil, acrossTransport(one.err))
	case one.complete:
		yield(Complete{}, nil)
	}
}

// produce runs the provider's side of one stream. It sends a copy of each record to the
// core's side until the stream ends, the core's side has left or the transport is hung
// up.
func (s *inProcessSession) produce(ctx context.Context, u Unit, one *stream) {
	defer close(one.records)

	one.complete, one.err = forward(s.served.Collect(ctx, u), func(record Record, encoded []byte) error {
		sent, err := copied(record, encoded)
		if err != nil {
			return err
		}
		select {
		case one.records <- sent:
			return nil
		case <-one.left:
			return context.Canceled
		case <-s.link.hungUp:
			return errHungUp
		}
	})
	// A provider whose context a hang-up cancelled may yield that cancellation, or
	// return with no error. The core's side gets the hang-up as the cause either way.
	cutShort := one.err == nil && !one.complete || errors.Is(one.err, context.Canceled)
	if cutShort && s.link.isHungUp() {
		one.err = errHungUp
	}
}

// copied returns a copy of a record, made from its encoding. forward hands on resources
// and quotas only.
func copied(record Record, encoded []byte) (Record, error) {
	if _, isQuota := record.(Quota); isQuota {
		return decode[Quota](encoded)
	}
	return decode[Resource](encoded)
}
