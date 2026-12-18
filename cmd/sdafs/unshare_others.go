//go:build !linux

package main

import "github.com/NBISweden/sdafs/internal/gofuseadapter"

func canUnshare() bool {
	return false
}

func isReExec() bool {
	return false
}

func reExecNewNS() error {
	return nil
}

func reExecRun(m *mainConfig, mount gofuseadapter.MountedFS) error {
	return nil
}
