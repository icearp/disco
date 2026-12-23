package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/icearp/disco/internal/fakeprovider"
	"github.com/icearp/disco/plugin"
)

// The test binary is also the plugin that the tests start. A test links it into a
// plugin folder, and the environment, which the plugin inherits, says what it does.
const (
	// contractVariable has the plugin describe itself with another contract version.
	contractVariable = "DISCO_TEST_CONTRACT"
	// keyVariable has the plugin describe itself with another key.
	keyVariable = "DISCO_TEST_KEY"
	// stderrVariable has the plugin write a text to stderr first.
	stderrVariable = "DISCO_TEST_STDERR"
	// dieVariable has the plugin exit after that, before it describes itself.
	dieVariable = "DISCO_TEST_DIE"
	// ranVariable names a file that the plugin makes as it starts. It holds the process
	// IDs of the plugin and of a process that the plugin leaves behind.
	ranVariable = "DISCO_TEST_RAN"
	// childVariable has the plugin start that process.
	childVariable = "DISCO_TEST_CHILD"
)

// errDied is the end of a plugin that dieVariable has exit.
var errDied = errors.New("the plugin died")

func TestMain(m *testing.M) {
	if name := filepath.Base(os.Args[0]); name == "disco-fake" || name == "disco-other" {
		if err := servePlugin(); err != nil {
			// A plugin that dies leaves the line that it was writing unfinished.
			if !errors.Is(err, errDied) {
				fmt.Fprintln(os.Stderr, err)
			}
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func servePlugin() error {
	if path := os.Getenv(ranVariable); path != "" {
		processes := strconv.Itoa(os.Getpid())
		if os.Getenv(childVariable) != "" {
			child := exec.CommandContext(context.Background(), "sleep", "60")
			if err := child.Start(); err != nil {
				return err
			}
			processes += " " + strconv.Itoa(child.Process.Pid)
		}
		if err := os.WriteFile(path, []byte(processes), 0o600); err != nil { //nolint:gosec // the test names the file
			return err
		}
	}
	if _, err := os.Stderr.WriteString(os.Getenv(stderrVariable)); err != nil {
		return err
	}
	if os.Getenv(dieVariable) != "" {
		return errDied
	}
	return plugin.Serve(described{fakeprovider.New()})
}

// described is the fake provider, with the key and the contract version that the
// environment gives, where it gives one.
type described struct {
	plugin.Provider
}

func (d described) Descriptor() plugin.Descriptor {
	descriptor := d.Provider.Descriptor()
	if version, given := os.LookupEnv(contractVariable); given {
		descriptor.ContractVersion = version
	}
	if key, given := os.LookupEnv(keyVariable); given {
		descriptor.Key = key
	}
	return descriptor
}
