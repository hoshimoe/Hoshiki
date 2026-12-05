//go:build !linux && !darwin && !windows

package transfer

// These systems have no rename that refuses an existing destination.
func publishDirectory(source, destination string) error {
	return renameIfAbsent(source, destination)
}
