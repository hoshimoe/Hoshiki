//go:build darwin

package transfer

import (
	"errors"

	"golang.org/x/sys/unix"
)

func publishDirectory(source, destination string) error {
	// RENAME_EXCL fails instead of replacing an existing destination.
	err := unix.RenamexNp(source, destination, unix.RENAME_EXCL)
	// Some network filesystems do not support the flag.
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
		return renameIfAbsent(source, destination)
	}
	return err
}
