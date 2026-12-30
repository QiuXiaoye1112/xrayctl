package state

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func restoreFixture(t *testing.T) (*Store, string, string) {
	t.Helper()
	s, _ := newTestStore(t)
	if err := os.MkdirAll(s.Paths.CertDir, 0750); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(s.Paths.CertDir, "test.key")
	if err := os.WriteFile(key, []byte("archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(s.Paths.TrafficFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Paths.TrafficFile, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	if err := s.BackupAll(archive); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("live"), 0600); err != nil {
		t.Fatal(err)
	}
	return s, archive, key
}

func checkContents(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("%s = %q, %v, want %q", path, data, err, want)
	}
}

func TestRestoreReplacesCertificates(t *testing.T) {
	s, archive, key := restoreFixture(t)
	if err := s.RestoreBackup(archive, true); err != nil {
		t.Fatal(err)
	}
	checkContents(t, key, "archive")
}

func TestSnapshotFailurePrecedesRuntimeStop(t *testing.T) {
	s, archive, key := restoreFixture(t)
	if err := os.Remove(s.Paths.TrafficFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(s.Paths.TrafficFile, 0700); err != nil {
		t.Fatal(err)
	}
	s.TrafficIsEnabled = func() bool { return true }
	s.TrafficRuntimeStop = func() error { t.Fatal("stopped runtime before snapshot"); return nil }
	if err := s.RestoreBackup(archive, true); err == nil || !strings.Contains(err.Error(), "快照") {
		t.Fatalf("snapshot error = %v", err)
	}
	checkContents(t, key, "live")
}

func TestRestoreWriteFailureRollsBack(t *testing.T) {
	s, archive, key := restoreFixture(t)
	cfg, err := s.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg["marker"] = "live"
	if err := s.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	s.TrafficIsEnabled = func() bool { return true }
	s.TrafficRuntimeStop = func() error {
		// Simulate the traffic destination becoming unwritable after the snapshot.
		if err := os.Remove(s.Paths.TrafficFile); err != nil {
			return err
		}
		return os.Mkdir(s.Paths.TrafficFile, 0700)
	}
	ensured := false
	s.TrafficRuntimeEnsure = func() error { ensured = true; return nil }
	if err := s.RestoreBackup(archive, true); err == nil || !ensured {
		t.Fatalf("write failure = %v, runtime ensured = %v", err, ensured)
	}
	checkContents(t, key, "live")
	cfg, err = s.ReadConfig()
	if err != nil || cfg["marker"] != "live" {
		t.Fatalf("lost original config: %v, %v", cfg, err)
	}
}

func TestRestartFailuresReported(t *testing.T) {
	for _, op := range []string{"commit", "restore"} {
		t.Run(op, func(t *testing.T) {
			s, archive, key := restoreFixture(t)
			first, second := errors.New("apply failed"), errors.New("restart failed")
			calls := 0
			s.IsServiceActive = func() bool { return true }
			s.RestartService = func(bool) error {
				calls++
				if calls == 1 {
					return first
				}
				return second
			}
			var err error
			if op == "commit" {
				cfg, e := s.ReadConfig()
				if e != nil {
					t.Fatal(e)
				}
				err = s.Commit(cfg, nil)
			} else {
				err = s.RestoreBackup(archive, true)
				checkContents(t, key, "live")
				matches, _ := filepath.Glob(filepath.Join(s.Paths.ConfigDir, ".xrayctl-restore-*", "file-0"))
				if len(matches) != 1 {
					t.Fatalf("missing recovery snapshot: %v", matches)
				}
			}
			out := s.Term.Out.(*bytes.Buffer).String()
			if calls != 2 || !errors.Is(err, first) || !errors.Is(err, second) || strings.Contains(out, "已回滚") || !strings.Contains(out, "回滚未完成") {
				t.Fatalf("calls %d error %v output %s", calls, err, out)
			}
		})
	}
}

func TestCommitDoesNotRestartPartialRollback(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	cfg, err := s.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	s.IsServiceActive = func() bool { return true }
	calls := 0
	cause := errors.New("failed restart")
	s.RestartService = func(bool) error {
		calls++
		if err := os.Remove(s.Paths.ConfigFile); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(s.Paths.ConfigFile, 0700); err != nil {
			t.Fatal(err)
		}
		return cause
	}
	err = s.Commit(cfg, nil)
	if calls != 1 || !errors.Is(err, cause) || !strings.Contains(err.Error(), "回滚未完成") {
		t.Fatalf("calls %d, error %v", calls, err)
	}
}
