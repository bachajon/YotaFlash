package webui

import (
	"fmt"
	"os"
	"testing"
)

// TestMain keeps every handler's state (saved profiles, the active profile,
// pending writes) in a scratch directory instead of the user's.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "yotaflash-webui-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("YOTAFLASH_STATE_DIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
