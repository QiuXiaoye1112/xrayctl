package state

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

// EnsureBackupDir creates BackupDir (0700) and verifies/writes its ownership marker.
func (s *Store) EnsureBackupDir() error {
	if fi, err := os.Lstat(s.Paths.BackupDir); err == nil {
		if (fi.Mode() & os.ModeSymlink) != 0 {
			return fmt.Errorf("备份目录不能是符号链接：%s", s.Paths.BackupDir)
		}
		if !fi.IsDir() {
			return fmt.Errorf("备份路径不是目录：%s", s.Paths.BackupDir)
		}
	}
	if err := os.MkdirAll(s.Paths.BackupDir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(s.Paths.BackupDir, 0o700)
	if fi, err := os.Lstat(s.Paths.BackupOwnershipFile); err == nil {
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("备份目录 ownership marker 不安全：%s", s.Paths.BackupOwnershipFile)
		}
		data, err := os.ReadFile(s.Paths.BackupOwnershipFile)
		if err != nil || strings.TrimSpace(string(data)) != config.BackupOwnershipMagic {
			return fmt.Errorf("备份目录 ownership marker 无效：%s", s.Paths.BackupOwnershipFile)
		}
	} else {
		if err := jsonx.WriteFileAtomic(s.Paths.BackupOwnershipFile, []byte(config.BackupOwnershipMagic+"\n"), 0o600, -1, -1); err != nil {
			return err
		}
	}
	return s.MetaResourceRegister("backupDir", s.Paths.BackupDir)
}

// BackupConfigQuiet copies config.json and meta.json into BackupDir.
func (s *Store) BackupConfigQuiet() (string, error) {
	if _, err := os.Stat(s.Paths.ConfigFile); os.IsNotExist(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	if err := s.EnsureBackupDir(); err != nil {
		return "", err
	}
	ts := time.Now().Format("20060102-150405")
	target := filepath.Join(s.Paths.BackupDir, "config-"+ts+".json")
	if err := copyFile(s.Paths.ConfigFile, target, 0o600); err != nil {
		return "", err
	}
	if _, err := os.Stat(s.Paths.MetaFile); err == nil {
		if err := copyFile(s.Paths.MetaFile, strings.TrimSuffix(target, ".json")+".meta.json", 0o600); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return target, nil
}

// BackupAll builds a 0600 tar.gz containing config, metadata, certificates, and traffic records
// using paths relative to "/" (stripping the leading slash) for full archive compatibility.
func (s *Store) BackupAll(target string) error {
	if err := s.EnsureConfig(); err != nil {
		return err
	}
	if target == "" {
		target = filepath.Join(s.Paths.BackupDir, "xrayctl-"+time.Now().Format("20060102-150405")+".tar.gz")
	}
	if s.TrafficIsEnabled != nil && s.TrafficIsEnabled() && s.TrafficCollectBestEff != nil {
		s.TrafficCollectBestEff()
	}
	if err := s.EnsureBackupDir(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("备份失败：%w", err)
	}
	gw := gzip.NewWriter(out)
	tw := tar.NewWriter(gw)
	addPath := func(absPath string) error {
		info, err := os.Stat(absPath)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return addFileToTar(tw, absPath, strings.TrimPrefix(absPath, "/"))
		}
		return filepath.WalkDir(absPath, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				hdr := &tar.Header{
					Name:     strings.TrimPrefix(p, "/") + "/",
					Mode:     0o750,
					Typeflag: tar.TypeDir,
					ModTime:  time.Now(),
				}
				return tw.WriteHeader(hdr)
			}
			if !d.Type().IsRegular() {
				return nil
			}
			return addFileToTar(tw, p, strings.TrimPrefix(p, "/"))
		})
	}
	for _, p := range []string{s.Paths.ConfigFile, s.Paths.MetaFile, s.Paths.CertDir, s.Paths.TrafficFile} {
		if err := addPath(p); err != nil {
			_ = tw.Close()
			_ = gw.Close()
			_ = out.Close()
			_ = os.Remove(target)
			return fmt.Errorf("备份失败：%w", err)
		}
	}
	if err := tw.Close(); err != nil {
		_ = gw.Close()
		_ = out.Close()
		_ = os.Remove(target)
		return err
	}
	if err := gw.Close(); err != nil {
		_ = out.Close()
		_ = os.Remove(target)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(target)
		return err
	}
	_ = os.Chmod(target, 0o600)
	s.Term.Info(fmt.Sprintf("备份已创建：%s（包含 Xray 配置、metadata、流量记录和证书副本，不含 Certbot 账户/lineage 数据）。", target))
	return nil
}

func addFileToTar(tw *tar.Writer, absPath, name string) error {
	fi, err := os.Stat(absPath)
	if err != nil {
		return err
	}
	f, err := os.Open(absPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	hdr := &tar.Header{
		Name:    name,
		Size:    fi.Size(),
		Mode:    int64(fi.Mode().Perm()),
		ModTime: fi.ModTime(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

func isUnsafeTarPath(name string) bool {
	if strings.HasPrefix(name, "/") {
		return true
	}
	cleaned := strings.TrimSuffix(name, "/")
	for _, part := range strings.Split(cleaned, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// RestoreBackup validates a tar.gz backup strictly (no absolute paths, .., or symlinks),
// snapshots live state, restores files, verifies Xray/extensions/traffic, and rolls back on failure.
func (s *Store) RestoreBackup(archive string, assumeYes bool) error {
	if archive == "" {
		var err error
		archive, err = s.Term.PromptValidated("备份文件路径", "", validate.ReadableFile, "备份文件不存在或不可读，请重新输入。")
		if err != nil {
			return err
		}
	}
	f, err := os.Open(archive)
	if err != nil {
		return fmt.Errorf("无法读取备份：%s", archive)
	}
	defer func() { _ = f.Close() }()

	if err := os.MkdirAll(s.Paths.TmpDir, 0o755); err != nil {
		return err
	}
	tempDir, err := os.MkdirTemp(s.Paths.TmpDir, "xrayctl-restore.*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tempDir) }()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return errors.New("不是有效的 tar.gz 备份。")
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	relConfig := strings.TrimPrefix(s.Paths.ConfigFile, "/")
	foundConfig := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("不是有效的 tar.gz 备份。")
		}
		if isUnsafeTarPath(hdr.Name) {
			return errors.New("备份包含不安全的路径。")
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return errors.New("备份中不允许包含符号链接。")
		}
		dest := filepath.Join(tempDir, filepath.FromSlash(hdr.Name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dest, 0o750); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
				return err
			}
			out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			if filepath.Clean(hdr.Name) == filepath.Clean(relConfig) {
				foundConfig = true
			}
		}
	}
	if !foundConfig {
		return fmt.Errorf("备份中没有 %s。", relConfig)
	}

	cfgSrc := filepath.Join(tempDir, filepath.FromSlash(relConfig))
	if fi, err := os.Lstat(cfgSrc); err != nil || !fi.Mode().IsRegular() {
		return errors.New("备份配置不是普通文件。")
	}
	if err := s.ValidateRestoreConfig(cfgSrc); err != nil {
		return errors.New("备份配置未通过检查。")
	}
	metaSrc := filepath.Join(tempDir, filepath.FromSlash(strings.TrimPrefix(s.Paths.MetaFile, "/")))
	if _, err := os.Stat(metaSrc); os.IsNotExist(err) {
		metaSrc = "" // Legacy archives without metadata need a fresh file.
	} else if err != nil {
		return err
	} else {
		metaObj, err := jsonx.ReadObject(metaSrc)
		if err != nil || ValidateMeta(metaObj) != nil {
			return errors.New("备份 metadata 无效，未修改当前配置。")
		}
	}
	trafficSrc := filepath.Join(tempDir, filepath.FromSlash(strings.TrimPrefix(s.Paths.TrafficFile, "/")))
	if _, err := os.Stat(trafficSrc); err == nil {
		tObj, err := jsonx.ReadObject(trafficSrc)
		if err != nil {
			return errors.New("备份流量记录无效，未修改当前配置。")
		}
		if v, ok := tObj["inbounds"]; ok && v != nil {
			if _, isMap := v.(map[string]any); !isMap {
				return errors.New("备份流量记录无效，未修改当前配置。")
			}
		}
	}

	if !assumeYes {
		ok, err := s.Term.Confirm("恢复会覆盖当前配置和托管证书，继续吗？", true)
		if err != nil {
			return err
		}
		if !ok {
			s.Term.Info("已取消。")
			return nil
		}
	}

	trafficEnabled := s.TrafficIsEnabled != nil && s.TrafficIsEnabled()
	if trafficEnabled && s.TrafficCollectBestEff != nil {
		s.TrafficCollectBestEff()
	}
	if _, err := s.BackupConfigQuiet(); err != nil {
		return fmt.Errorf("恢复前备份失败：%w", err)
	}

	// Stage the replacement beside the certificate directory. Keep the original
	// tree intact by renaming it on the same filesystem, including ownership.
	certDir := filepath.Clean(s.Paths.CertDir)
	if err := platform.MakeRuntimeDir(s.Paths.ConfigDir, 0750); err != nil {
		return err
	}
	if err := platform.MakeRuntimeDir(filepath.Dir(certDir), 0755); err != nil {
		return err
	}
	snapDir, err := os.MkdirTemp(filepath.Dir(certDir), ".xrayctl-restore-*")
	if err != nil {
		return err
	}
	keepSnapshot := false
	defer func() {
		if !keepSnapshot {
			if err := os.RemoveAll(snapDir); err != nil {
				s.Term.Warn(err.Error())
			}
		}
	}()
	oldCerts := filepath.Join(snapDir, "original")
	newCerts := filepath.Join(snapDir, "replacement")
	if fi, err := os.Lstat(certDir); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("证书路径不是普通目录：%s", certDir)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := platform.MakeRuntimeDir(newCerts, 0750); err != nil {
		return err
	}
	certSrc := filepath.Join(tempDir, strings.TrimPrefix(certDir, "/"))
	if fi, err := os.Stat(certSrc); err == nil {
		if !fi.IsDir() {
			return errors.New("备份证书路径不是目录")
		}
		if err := copyDir(certSrc, newCerts); err != nil {
			return fmt.Errorf("准备证书失败：%w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	files := []restoreFile{
		{target: s.Paths.ConfigFile, source: cfgSrc, mode: 0640},
		{target: s.Paths.MetaFile, source: metaSrc, mode: 0600},
	}
	if _, err := os.Stat(trafficSrc); err == nil {
		files = append(files, restoreFile{target: s.Paths.TrafficFile, source: trafficSrc, mode: 0600})
	} else if !os.IsNotExist(err) {
		return err
	}
	for i := range files {
		if err := files[i].snapshot(filepath.Join(snapDir, fmt.Sprintf("file-%d", i))); err != nil {
			return fmt.Errorf("创建恢复快照失败：%w", err)
		}
	}
	if trafficEnabled && s.TrafficRuntimeStop != nil {
		if err := s.TrafficRuntimeStop(); err != nil {
			return fmt.Errorf("无法安全停止现有流量统计规则，已取消恢复：%w", err)
		}
	}

	var restoredCfg, restoredMeta map[string]any
	var movedOld, installedNew, restartAttempted bool
	apply := func() error {
		if err := os.Rename(certDir, oldCerts); err == nil {
			movedOld = true
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(newCerts, certDir); err != nil {
			return err
		}
		installedNew = true
		for i := range files {
			if err := files[i].install(); err != nil {
				return err
			}
		}
		if err := s.EnsureMeta(); err != nil {
			return err
		}
		if s.SetupRuntimeAccess != nil {
			if err := s.SetupRuntimeAccess(); err != nil {
				return err
			}
		}
		if err := s.ValidateRestoreConfig(s.Paths.ConfigFile); err != nil {
			return err
		}
		var err error
		restoredCfg, err = s.ReadConfig()
		if err != nil {
			return err
		}
		restoredMeta, err = jsonx.ReadObject(s.Paths.MetaFile)
		if err != nil {
			return err
		}
		if s.RestartService != nil {
			restartAttempted = true
			if err := s.RestartService(false); err != nil {
				return err
			}
		}
		if s.TrafficRuntimeEnsure != nil {
			if err := s.TrafficRuntimeEnsure(); err != nil {
				return err
			}
		}
		for _, ext := range s.Ext.All() {
			if err := ext.RestoreVerify(restoredCfg, restoredMeta); err != nil {
				return err
			}
		}
		return nil
	}
	if cause := apply(); cause != nil {
		var rollbackErr error
		record := func(err error) {
			if err != nil {
				rollbackErr = errors.Join(rollbackErr, err)
			}
		}
		if installedNew {
			record(os.Rename(certDir, newCerts))
		}
		if movedOld {
			record(os.Rename(oldCerts, certDir))
		}
		for _, file := range files {
			if file.changed {
				record(file.restore())
			}
		}
		if installedNew && rollbackErr == nil {
			if s.SetupRuntimeAccess != nil {
				record(s.SetupRuntimeAccess())
			}
			if restartAttempted && files[0].original != "" && rollbackErr == nil {
				record(s.RestartService(false))
			}
			origCfg := jsonx.ReadObjectOrEmpty(s.Paths.ConfigFile)
			origMeta := s.ReadMetaOrEmpty()
			for _, ext := range s.Ext.All() {
				record(ext.RestoreRollback(origCfg, origMeta))
			}
		}
		if s.TrafficRuntimeEnsure != nil {
			record(s.TrafficRuntimeEnsure())
		}
		if rollbackErr != nil {
			keepSnapshot = true
			rollbackErr = fmt.Errorf("已保留恢复目录 %s：%w", snapDir, rollbackErr)
		}
		return s.rollbackResult(fmt.Errorf("恢复失败：%w", cause), rollbackErr)
	}

	for _, ext := range s.Ext.All() {
		ext.RestorePost(restoredCfg, restoredMeta)
	}
	s.Term.Info("备份已恢复。")

	warned := 0
	for _, id := range s.MetaCertList() {
		if s.MetaCertGetField(id, "source") != "letsencrypt" || s.MetaCertGetField(id, "autoRenew") != "true" {
			continue
		}
		certName := s.MetaCertGetField(id, "certName")
		if _, err := os.Stat(filepath.Join(s.Paths.CertbotConfigDir, "live", certName)); err != nil {
			s.Term.Warn(fmt.Sprintf("证书 %s: 副本已恢复，但 Certbot lineage 缺失，无法自动续期。请重新签发。", id))
			warned++
		}
	}
	if warned > 0 {
		s.Term.Warn(fmt.Sprintf("共 %d 张 Let's Encrypt 证书缺少 Certbot 续期数据。", warned))
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return jsonx.WriteFileAtomic(dst, data, mode, -1, -1)
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return platform.MakeRuntimeDir(target, 0o750)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return copyFile(p, target, info.Mode().Perm())
	})
}

// restoreFile records whether a successful replacement must be undone.
type restoreFile struct {
	target, source, original string
	mode                     os.FileMode
	changed                  bool
}

func (f *restoreFile) snapshot(path string) error {
	info, err := os.Lstat(f.target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("无法备份非普通文件 %s", f.target)
	}
	if err := copyFile(f.target, path, 0600); err != nil {
		return err
	}
	f.original = path
	return nil
}

func (f *restoreFile) install() error {
	if f.source == "" {
		if err := removeIfPresent(f.target); err != nil {
			return err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(f.target), 0700); err != nil {
			return err
		}
		if err := copyFile(f.source, f.target, f.mode); err != nil {
			return err
		}
	}
	f.changed = true
	return nil
}

func (f restoreFile) restore() error {
	if f.original == "" {
		return removeIfPresent(f.target)
	}
	return copyFile(f.original, f.target, f.mode)
}

func removeIfPresent(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
