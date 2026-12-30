package platform

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestMakeRuntimeDirStrictUmask(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(base, 0700); err != nil {
		t.Fatal(err)
	}
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	leaf := filepath.Join(base, "local", "etc", "xray")
	if err := MakeRuntimeDir(leaf, 0750); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{base: 0700, filepath.Join(base, "local"): 0755, filepath.Dir(leaf): 0755, leaf: 0750} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s = %o, want %o", path, fi.Mode().Perm(), want)
		}
	}
}
