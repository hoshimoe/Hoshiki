//go:build !windows

package transfer

import (
	"errors"
	"os"
)

// renameIfAbsent moves the finished stage into place unless something already
// exists there. It serves systems and filesystems without a rename that refuses
// an existing destination. rename(2) itself still refuses a non-empty directory
// or a file at the destination, so only an empty directory created between the
// check and the rename could be replaced, and it holds nothing to lose.
func renameIfAbsent(source, destination string) error {
	if _, err := os.Lstat(destination); err == nil {
		return &os.LinkError{Op: "rename", Old: source, New: destination, Err: os.ErrExist}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(source, destination)
}
