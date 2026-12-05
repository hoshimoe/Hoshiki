//go:build linux

package transfer

import (
	"errors"

	"golang.org/x/sys/unix"
)

func publishDirectory(source, destination string) error {
	err := unix.Renameat2(unix.AT_FDCWD, source, unix.AT_FDCWD, destination, unix.RENAME_NOREPLACE)
	// Kernels before 3.15 and some network or FUSE filesystems lack the flag.
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
		return renameIfAbsent(source, destination)
	}
	return err
}
