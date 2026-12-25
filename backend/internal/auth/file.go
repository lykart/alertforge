//go:build !js

package auth

import (
	"os"

	"golang.org/x/sys/unix"
)

func openCredential(path string) (*os.File, error) {
	// Nonblocking open prevents a FIFO from blocking before the type check.
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}
