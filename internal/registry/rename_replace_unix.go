//go:build !windows

package registry

import "os"

func renameReplace(from, to string) error {
	return os.Rename(from, to)
}
