// Package apppaths locates the user's packages, recovery records and logs.
package apppaths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ProfileRoot preserves the existing location of saved profiles and images.
func ProfileRoot() string {
	if dir := os.Getenv("YOTAFLASH_STATE_DIR"); dir != "" {
		return dir
	}
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "YotaFlash")
	}
	return "yotaflash-state"
}

func Root() string {
	if dir := os.Getenv("YOTAFLASH_STATE_DIR"); dir != "" {
		return dir
	}
	if dir, err := os.UserHomeDir(); err == nil {
		return filepath.Join(dir, "yotaflash")
	}
	return ProfileRoot()
}

// CUWDirs returns package directories in lookup order. An explicit override
// restricts lookup to that directory.
func CUWDirs() []string {
	if dir := os.Getenv("YOTAFLASH_CUW_DIR"); dir != "" {
		return []string{dir}
	}
	dirs := []string{filepath.Join(Root(), "cuw")}
	if cwd, err := filepath.Abs("cuw"); err == nil && cwd != dirs[0] {
		dirs = append(dirs, cwd)
	}
	if exe, err := os.Executable(); err == nil {
		d := filepath.Join(filepath.Dir(exe), "cuw")
		if d != dirs[0] && d != dirs[len(dirs)-1] {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// LegacyRecoveryRoot keeps an interrupted web write and all of its companion
// files together through an upgrade. An empty result selects the current root.
func LegacyRecoveryRoot(current, previous string) (string, error) {
	if filepath.Clean(current) == filepath.Clean(previous) {
		return "", nil
	}
	pending := func(root string) (bool, error) {
		for _, name := range []string{"journal.json", "wican.json"} {
			_, err := os.Stat(filepath.Join(root, "pending", name))
			if err == nil {
				return true, nil
			}
			if !errors.Is(err, os.ErrNotExist) {
				return false, err
			}
		}
		return false, nil
	}
	if exists, err := pending(previous); err != nil || !exists {
		return "", err
	}
	if exists, err := pending(current); err != nil {
		return "", err
	} else if exists {
		return "", fmt.Errorf("pending recovery records exist in both the previous and current data directories")
	}
	return previous, nil
}
