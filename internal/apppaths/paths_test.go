package apppaths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUserFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("YOTAFLASH_STATE_DIR", "")
	t.Setenv("YOTAFLASH_CUW_DIR", "")
	root := filepath.Join(home, "yotaflash")
	if Root() != root || CUWDirs()[0] != filepath.Join(root, "cuw") {
		t.Fatalf("root %q, package directories %v", Root(), CUWDirs())
	}
	t.Setenv("YOTAFLASH_STATE_DIR", home)
	t.Setenv("YOTAFLASH_CUW_DIR", root)
	if dirs := CUWDirs(); Root() != home || len(dirs) != 1 || dirs[0] != root {
		t.Fatalf("overrides: root %q, package directories %v", Root(), dirs)
	}
}

func TestRecoveryAcrossUpgrade(t *testing.T) {
	for _, name := range []string{"journal.json", "wican.json"} {
		t.Run(name, func(t *testing.T) {
			old, current := t.TempDir(), t.TempDir()
			for _, dir := range []string{old, current} {
				if err := os.Mkdir(filepath.Join(dir, "pending"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if legacy, err := LegacyRecoveryRoot(current, old); legacy != "" || err != nil {
				t.Fatalf("clean startup: %q, %v", legacy, err)
			}
			for _, dir := range []string{old, current} {
				if err := os.WriteFile(filepath.Join(dir, "pending", name), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
				legacy, err := LegacyRecoveryRoot(current, old)
				if dir == old && (legacy != old || err != nil) || dir == current && err == nil {
					t.Fatalf("record in %s: %q, %v", dir, legacy, err)
				}
			}
		})
	}
}
