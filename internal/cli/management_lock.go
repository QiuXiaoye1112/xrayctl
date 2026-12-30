package cli

import (
	"fmt"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
)

// Acquire before reading the candidate's base, always before the traffic lock.
// Locking only Commit would still allow a stale candidate to win.
func (a *App) managementLock() (*platform.FileLock, error) {
	lock, err := platform.AcquireLock(a.Paths.LockFile, 100, 50*time.Millisecond)
	if err != nil {
		return nil, fmt.Errorf("无法取得管理锁，请稍后重试（%w）", err)
	}
	return lock, nil
}

func (a *App) withManagementLock(fn func() error) error {
	lock, err := a.managementLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	return fn()
}
