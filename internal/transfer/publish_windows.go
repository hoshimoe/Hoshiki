//go:build windows

package transfer

import "os"

func publishDirectory(source, destination string) error {
	// MoveFileEx, used by os.Rename, refuses an existing destination directory.
	return os.Rename(source, destination)
}
