package platform

import (
	"fmt"
	"os"
	"path/filepath"
)

// MakeRuntimeDir sets exact modes on newly created directories, even under
// umask 0077. Never relax permissions on existing ancestors.
func MakeRuntimeDir(path string, mode os.FileMode) error {
	path = filepath.Clean(path)
	if fi, err := os.Stat(path); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("%s 不是目录", path)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(path)
	if parent != path {
		if err := MakeRuntimeDir(parent, 0755); err != nil {
			return err
		}
	}
	if err := os.Mkdir(path, mode); err != nil {
		if os.IsExist(err) {
			if fi, e := os.Stat(path); e == nil && fi.IsDir() {
				return nil
			}
		}
		return err
	}
	return os.Chmod(path, mode)
}
