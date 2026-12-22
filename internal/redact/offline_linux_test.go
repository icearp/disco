//go:build amd64 || arm64

package redact_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/icearp/disco/internal/redact"
)

// childTask names the environment variable that makes this test binary do one task and
// exit, in place of running the tests. The tests below start the binary again with it.
const childTask = "DISCO_REDACT_TEST_CHILD"

// TestMain runs the tests, or the task that childTask names. A task runs after
// noInternetSockets, in a process of its own, because the filter cannot be taken off
// again and would kill the tests of any package that opens a socket.
func TestMain(m *testing.M) {
	task := os.Getenv(childTask)
	if task == "" {
		os.Exit(m.Run())
	}
	if err := noInternetSockets(); err != nil {
		fmt.Fprintln(os.Stderr, "install the socket filter:", err)
		os.Exit(2)
	}
	switch task {
	case "scan":
		os.Exit(scanOnce())
	case "dial 127.0.0.1:1", "dial [::1]:1":
		// The kernel ends the process inside this call, so the lines after it do not run.
		_, err := new(net.Dialer).DialContext(context.Background(), "tcp", strings.TrimPrefix(task, "dial "))
		fmt.Fprintln(os.Stderr, "the dial returned:", err)
		os.Exit(0)
	default:
		fmt.Fprintln(os.Stderr, "unknown task:", task)
		os.Exit(2)
	}
}

// scanOnce makes a scanner, scans text that holds one planted token, and returns the
// exit status: 0 when the scanner found that token.
func scanOnce() int {
	scanner, err := redact.NewScanner()
	if err != nil {
		fmt.Fprintln(os.Stderr, "NewScanner:", err)
		return 1
	}
	token := madeUpToken()
	found := scanner.Find(`{"Token":"` + token + `"}`)
	if len(found) != 1 || found[0].Secret != token {
		fmt.Fprintf(os.Stderr, "Find gave %d findings, want the planted token\n", len(found))
		return 1
	}
	return 0
}

// noInternetSockets installs a seccomp filter on every thread of this process. From
// then on the kernel kills the process the moment it asks for an IPv4 or IPv6 socket,
// which every connection and every DNS query over the network starts with. A socket of
// another family, such as a Unix socket, is let through.
//
// The filter is a classic BPF program, run by the kernel on each system call. It is a
// test's tripwire and no sandbox: it does not check which system-call table the call
// came through. The build constraint names two architectures where socket(2) is a
// system call of its own and the machine is little-endian, which the offset of the
// first argument's low half rests on.
func noInternetSockets() error {
	const (
		systemCallNumber = 0  // offset of seccomp_data.nr
		firstArgument    = 16 // offset of seccomp_data.args[0], its low 32 bits
	)
	filter := [...]unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: systemCallNumber},
		// Not socket(2): jump over the next four instructions, to "allow".
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.SYS_SOCKET, Jt: 0, Jf: 4},
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: firstArgument},
		// IPv4: jump over one instruction, to "kill".
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.AF_INET, Jt: 1, Jf: 0},
		// Not IPv6 either: jump over one instruction, to "allow".
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: unix.AF_INET6, Jt: 0, Jf: 1},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
	}
	program := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	// Without this the kernel lets only a privileged process install a filter.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", err)
	}
	// TSYNC puts the filter on every thread that the Go runtime has started, and not
	// only on the one that makes this call.
	_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER,
		unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&program))) //nolint:gosec // seccomp(2) takes a pointer to the program, and x/sys/unix wraps the call in no function
	if errno != 0 {
		return fmt.Errorf("seccomp(SECCOMP_SET_MODE_FILTER): %w", errno)
	}
	return nil
}

// runChild starts this test binary again to do one task under the socket filter, and
// returns how it ended.
func runChild(t *testing.T, task string) error {
	t.Helper()
	child := exec.CommandContext(t.Context(), os.Args[0]) //nolint:gosec // the test binary itself
	child.Env = append(os.Environ(), childTask+"="+task)
	output, err := child.CombinedOutput()
	if len(output) > 0 {
		t.Logf("the %s child wrote: %s", task, output)
	}
	return err
}

// Betterleaks scans without the network: a process that the kernel would kill at its
// first request for an internet socket loads the rules and finds a planted token.
// docs/architecture.md, "Done when" of build step 2: "Betterleaks scans with the
// network unreachable."
func TestAScanAsksForNoInternetSocket(t *testing.T) {
	t.Parallel()
	if err := runChild(t, "scan"); err != nil {
		t.Errorf("the scan under the socket filter ended with: %v", err)
	}
}

// The filter does what the test above rests on: a process under it that dials, over
// IPv4 or over IPv6, is killed by SIGSYS. Without this test, a filter that lets a
// socket through would go unseen.
func TestTheSocketFilterKillsADial(t *testing.T) {
	t.Parallel()
	for _, address := range []string{"127.0.0.1:1", "[::1]:1"} {
		err := runChild(t, "dial "+address)

		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Errorf("the dial of %s under the socket filter ended with %v, want it killed", address, err)
			continue
		}
		status, ok := exit.Sys().(syscall.WaitStatus)
		if !ok || !status.Signaled() || status.Signal() != syscall.SIGSYS {
			t.Errorf("the dial of %s under the socket filter ended with %v, want it killed by SIGSYS", address, err)
		}
	}
}
