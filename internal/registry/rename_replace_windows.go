//go:build windows

package registry

import "golang.org/x/sys/windows"

func renameReplace(from, to string) error {
	return windows.Rename(from, to)
}
