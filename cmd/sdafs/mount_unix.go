//go:build unix

package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"syscall"
)

const DAEMON_MARKER = "SDAFS_DAEMON"
const DAEMON_VALUE = "yes"

// detachIfNeeded daemonizes if needed. It does this by setting a marker and
// re-execing with a pipe for communication any issues on the initial mount
// (we use a pipe rather than just preserving os.Stderr to be able to know
// if we need to set a non-zero exit code).
func detachIfNeeded(c mainConfig) (*os.File, error) {
	if c.foreground {
		return nil, nil
	}

	if os.Getenv(DAEMON_MARKER) == DAEMON_VALUE {
		// child

		err := os.Stdin.Close()
		if err != nil {
			return nil, fmt.Errorf("couldn't close stdin after detach: %w", err)
		}

		err = os.Stdout.Close()
		if err != nil {
			return nil, fmt.Errorf("couldn't close stdout after detach: %w", err)
		}

		// We keep the pipe-as-stderr but return it as the error pipe
		return os.Stderr, nil
	}

	err := os.Setenv(DAEMON_MARKER, DAEMON_VALUE)
	if err != nil {
		return nil, fmt.Errorf("set marker environment value: %w", err)
	}

	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("couldn't create pipe for communication: %w", err)
	}

	p := os.ProcAttr{
		Sys: &syscall.SysProcAttr{
			Setsid: true,
		},
		Files: []*os.File{

			w, w, w},
	}

	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("couldn't determine executable for detach: %w", err)
	}
	proc, err := os.StartProcess(executable, os.Args, &p)

	if err != nil || proc == nil {
		log.Fatalf("Failed to re-exec for detach: %v", err)
	}

	err = w.Close()
	if err != nil {
		log.Fatalf("failure while closing intercommunication pipe: %v", err)
	}

	// This is expected to be small
	errortext, err := io.ReadAll(r)

	if err != nil {
		log.Fatalf("failed to read error stream from detached process: %v", err)
	}

	if string(errortext) == GOOD_MOUNT_MARKER {
		os.Exit(0)
	}

	for i := 0; i < len(errortext); {

		n, err := os.Stderr.Write(errortext[i:])

		i += n
		if err != nil {
			log.Fatalf("error while writing: %v", err)
		}
	}

	os.Exit(1)

	return nil, err
}
