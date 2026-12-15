package plugin

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

// TransportVariable is the environment variable with which the core names the transport
// a plugin is to serve. A plugin started without it serves JSON Lines.
const TransportVariable = "DISCO_TRANSPORT"

// ErrRecordCount is the error of a stream whose end line names another number of
// records than the core received, or names none. A transport makes it on the core's
// side, and its code is Internal. The design's table of unit outcomes gives a wrong
// record count the outcome Failed and another error after records the outcome Partial,
// so the core has to tell this error from every other.
var ErrRecordCount = errors.New("the stream's record count does not match what arrived")

// ErrUnknownTransport is the error of a plugin that was asked for a transport it was
// not built with.
var ErrUnknownTransport = errors.New("unknown transport")

// A Transport carries Provider across the plugin's stdin and stdout.
type Transport interface {
	// Name is the name the core and a plugin's descriptor use for it: "jsonl".
	Name() string

	// Serve is the plugin's side. It answers the core on rw until the core hangs up.
	Serve(p Provider, rw io.ReadWriteCloser) error

	// Dial is the core's side. It returns a Provider that forwards to the plugin on rw,
	// and a Closer that hangs up. Closing rw closes the plugin's stdin and leaves the
	// plugin's stdout readable, so that the hang-up can read what the plugin still
	// writes.
	Dial(rw io.ReadWriteCloser) (Provider, io.Closer, error)
}

// transports holds every transport this program was built with, by name.
//
//nolint:gochecknoglobals // the design's Register adds to a list that the whole program shares
var transports = struct {
	mu     sync.Mutex
	byName map[string]Transport
}{byName: map[string]Transport{jsonLinesName: jsonLines{}}}

// Register adds a transport to the ones this program speaks. JSON Lines is always among
// them. Register panics when the name is taken, as database/sql does for a driver: two
// transports of one name are a fault of the build, and no caller could handle it.
func Register(t Transport) {
	transports.mu.Lock()
	defer transports.mu.Unlock()

	if _, taken := transports.byName[t.Name()]; taken {
		panic("plugin: Register called twice for the transport " + t.Name())
	}
	transports.byName[t.Name()] = t
}

// Lookup returns the transport of a name, and whether this program was built with it.
func Lookup(name string) (Transport, bool) {
	transports.mu.Lock()
	defer transports.mu.Unlock()

	found, known := transports.byName[name]
	return found, known
}

// Serve runs the chosen transport on stdin and stdout until the core hangs up. The core
// chooses with the environment variable DISCO_TRANSPORT, and a plugin started without
// it serves JSON Lines. Serve fails with ErrUnknownTransport when the plugin was not
// built with the transport the variable names.
func Serve(p Provider) error {
	name := os.Getenv(TransportVariable)
	if name == "" {
		name = jsonLinesName
	}
	chosen, known := Lookup(name)
	if !known {
		return fmt.Errorf("%w: %s is %q, and this plugin was not built with that transport",
			ErrUnknownTransport, TransportVariable, name)
	}
	if err := chosen.Serve(p, stdio{}); err != nil {
		return fmt.Errorf("serve the core over %s: %w", name, err)
	}
	return nil
}

// stdio is the process's stdin and stdout as one stream.
type stdio struct{}

func (stdio) Read(p []byte) (int, error) { return os.Stdin.Read(p) } //nolint:wrapcheck // an io.Reader passes io.EOF on unchanged

func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) } //nolint:wrapcheck // an io.Writer passes its error on unchanged

func (stdio) Close() error {
	return errors.Join(os.Stdin.Close(), os.Stdout.Close())
}
