package agent

import "syscall"

// An absent tunnel is an error. Never retry via eth0.
func bindTunnel(c syscall.RawConn) error {
	var sockErr error
	if err := c.Control(func(fd uintptr) {
		sockErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, "utun")
	}); err != nil {
		return err
	}
	return sockErr
}
