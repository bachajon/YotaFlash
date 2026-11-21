package ecu

import (
	"golang.org/x/sys/windows"
	"os"
)

// Windows does not expose directory fsync through os.File.
func syncJournalDirectory(string) error { return nil }

func lockAdapter(file *os.File) error {
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}
