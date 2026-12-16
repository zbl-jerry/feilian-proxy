//go:build !linux

package agent

import "syscall"

func bindTunnel(syscall.RawConn) error { return errUnavailable }
