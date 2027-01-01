package state

import (
	"errors"
	"fmt"
	"os"

	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

// MetaMutator describes a metadata transformation inside a state commit transaction.
type MetaMutator struct {
	Name           string
	Tag            string
	MetaPatch      map[string]any
	ListenerChange bool
	Args           []string
	Apply          func(meta map[string]any) error
}

// ValidateSupportedCapabilities checks every inbound against the protocol registry.
func (s *Store) ValidateSupportedCapabilities(cfg map[string]any) error {
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok {
			return errors.New("入站配置必须是 JSON 对象。")
		}
		if err := s.Protocols.ValidateInbound(inb); err != nil {
			return fmt.Errorf("入站 %q 校验失败：%w", jsonx.String(inb, "tag"), err)
		}
	}
	return nil
}

// ValidateCandidate validates JSON structure, protocol capabilities, and (when installed)
// executes `xray run -test -format json -config <candidate>`.
func (s *Store) ValidateCandidate(cfg map[string]any) error {
	if cfg == nil {
		return errors.New("JSON 结构检查失败。")
	}
	if _, ok := cfg["inbounds"].([]any); !ok {
		return errors.New("JSON 结构检查失败：缺少 inbounds 数组。")
	}
	if _, ok := cfg["outbounds"].([]any); !ok {
		return errors.New("JSON 结构检查失败：缺少 outbounds 数组。")
	}
	if err := s.ValidateSupportedCapabilities(cfg); err != nil {
		return err
	}
	if s.XrayInstalled() {
		tmp, err := s.TempJSONFile()
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(tmp) }()
		data, err := s.Protocols.MarshalConfig(cfg)
		if err != nil {
			return err
		}
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return err
		}
		res, err := s.Platform.Run(s.Paths.XrayBin, "run", "-test", "-format", "json", "-config", tmp)
		if err != nil {
			s.Term.Error("Xray 核心拒绝了新配置，原始错误如下：", res.Stdout+res.Stderr)
			return ui.Reported(fmt.Errorf("Xray config test failed: %w", err))
		}
	}
	return nil
}

// ValidateRestoreConfig checks structure and `xray run -test` without rejecting
// legacy inbound protocols during restore.
func (s *Store) ValidateRestoreConfig(path string) error {
	cfg, err := jsonx.ReadObject(path)
	if err != nil {
		return err
	}
	if _, ok := cfg["inbounds"].([]any); !ok {
		return errors.New("恢复配置缺少 inbounds 数组。")
	}
	if _, ok := cfg["outbounds"].([]any); !ok {
		return errors.New("恢复配置缺少 outbounds 数组。")
	}
	if s.XrayInstalled() {
		res, err := s.Platform.Run(s.Paths.XrayBin, "run", "-test", "-format", "json", "-config", path)
		if err != nil {
			s.Term.Error("恢复配置未通过 Xray 核心检查。", res.Stdout+res.Stderr)
			return ui.Reported(err)
		}
	}
	return nil
}

// PrepareCandidateWithUserStats mirrors Bash state_apply_candidate_file:
// ensures managed user stats are preserved or auto-enabled on first authenticated user.
func (s *Store) PrepareCandidateWithUserStats(candidate map[string]any) (map[string]any, error) {
	if s.TrafficManagedConfig != nil && s.TrafficManagedConfig() {
		if !jsonx.Bool(jsonx.Map(candidate, "xrayctlUserStats"), "enabled") {
			return nil, errors.New("用户流量管理正在使用此配置；拒绝移除统计配置。")
		}
		addr := jsonx.String(jsonx.Map(candidate, "api"), "listen")
		if s.TrafficPrepareConfig != nil {
			return s.TrafficPrepareConfig(candidate, addr)
		}
		return candidate, nil
	}
	if s.TrafficHasClients != nil && s.TrafficHasClients(candidate) && !jsonx.Bool(jsonx.Map(candidate, "xrayctlUserStats"), "enabled") {
		addr := jsonx.String(jsonx.Map(candidate, "api"), "listen")
		if addr == "" && s.TrafficChooseAddress != nil {
			addr, _ = s.TrafficChooseAddress(candidate)
		}
		if addr != "" && s.TrafficPrepareConfig != nil {
			if prepared, err := s.TrafficPrepareConfig(candidate, addr); err == nil {
				return prepared, nil
			}
		}
		s.Term.Warn("用户统计暂无法自动启用，入站仍会继续配置；请检查统计 API 和用户标识。")
	}
	return candidate, nil
}

func (s *Store) rollbackResult(cause, rollbackErr error) error {
	if rollbackErr != nil {
		err := errors.Join(cause, fmt.Errorf("回滚未完成，请检查配置和服务状态：%w", rollbackErr))
		s.Term.Error(err.Error())
		return ui.Reported(err)
	}
	if cause != nil && !ui.IsReported(cause) {
		s.Term.Error(fmt.Sprintf("操作失败，已回滚：%v", cause))
	} else {
		s.Term.Warn("操作失败，已回滚。")
	}
	return ui.Reported(cause)
}

var ErrPreview = errors.New("configuration preview")

// Commit validates, writes config + meta atomically, executes extension hooks,
// restarts Xray if running, migrates renamed traffic records, and rolls back on failure.
func (s *Store) Commit(candidate map[string]any, mutator *MetaMutator) error {
	if err := s.Term.CheckAnswers(); err != nil {
		return err
	}
	reconciling := s.UserStatsReconciling
	if !reconciling {
		if err := s.EnsureConfig(); err != nil {
			return err
		}
	}
	candidate = jsonx.Clone(candidate)
	if s.SyncPrefer6 != nil {
		if err := s.SyncPrefer6(candidate); err != nil {
			return err
		}
	}

	s.Term.Step(1, 3, "校验 JSON 与 Xray 核心")
	if err := s.ValidateCandidate(candidate); err != nil {
		s.Term.StepDone(false)
		return err
	}
	s.Term.StepDone(true)

	oldActive := s.IsServiceActive != nil && s.IsServiceActive()
	if !s.Preview && !reconciling && s.SetupRuntimeAccess != nil {
		if err := s.SetupRuntimeAccess(); err != nil {
			return err
		}
	}

	configSnapshot, err := s.ReadConfig()
	if err != nil {
		return err
	}
	metaSnapshot, err := jsonx.ReadObject(s.Paths.MetaFile)
	if err != nil {
		return err
	}

	metaCandidate := jsonx.Clone(metaSnapshot)
	if mutator != nil && mutator.Apply != nil {
		if err := mutator.Apply(metaCandidate); err != nil {
			return err
		}
	}
	if !reconciling && len(jsonx.Slice(jsonx.Map(metaCandidate, "domainTemplates"), "userBindings")) > 0 {
		resolved := s.ResolveUserTemplateBindings(candidate, metaCandidate)
		if !jsonx.Equal(metaCandidate, resolved) {
			metaCandidate = resolved
		}
	}
	if err := ValidateMeta(metaCandidate); err != nil {
		return err
	}

	if s.Preview {
		s.previewChanges(configSnapshot, candidate, metaSnapshot, metaCandidate)
		return ErrPreview
	}
	txCtx := &extension.TxContext{
		CandidateCfg:   candidate,
		SourceMeta:     metaCandidate,
		ConfigSnapshot: configSnapshot,
		MetaSnapshot:   metaSnapshot,
		OldActive:      oldActive,
		Scratch:        map[string]any{},
	}
	if mutator != nil {
		txCtx.MetaMutator = mutator.Name
		txCtx.MutatorTag = mutator.Tag
		txCtx.MetaPatch = mutator.MetaPatch
		txCtx.ListenerChange = mutator.ListenerChange
	}
	for _, ext := range s.Ext.All() {
		if err := ext.TxPrepare(txCtx); err != nil {
			return err
		}
	}

	var trafficLock *platform.FileLock
	if _, err := os.Stat(s.Paths.TrafficFile); err == nil {
		if jsonx.Bool(jsonx.Map(configSnapshot, "xrayctlUserStats"), "enabled") ||
			jsonx.Bool(jsonx.Map(candidate, "xrayctlUserStats"), "enabled") {
			if !s.TrafficLockHeld && s.TrafficAcquireLock != nil {
				lock, err := s.TrafficAcquireLock()
				if err != nil {
					return fmt.Errorf("流量采集正在运行，配置暂未提交：%w", err)
				}
				trafficLock = lock
				s.TrafficLockHeld = true
				defer func() {
					s.TrafficLockHeld = false
					trafficLock.Release()
				}()
			}
			if oldActive && !reconciling && s.TrafficCollectLocked != nil {
				if err := s.TrafficCollectLocked(); err != nil {
					s.Term.Warn("重启前未能采集用户流量，该间隔可能丢失。")
				}
			}
		}
	}

	rollback := func(cause error) error {
		restoreErr := errors.Join(s.WriteConfigAtomic(configSnapshot), s.WriteMetaAtomic(metaSnapshot))
		// Never restart against a partially restored config/metadata pair.
		if restoreErr != nil {
			return s.rollbackResult(cause, restoreErr)
		}
		for _, ext := range s.Ext.All() {
			if err := ext.TxRollback(txCtx); err != nil {
				restoreErr = errors.Join(restoreErr, fmt.Errorf("%s 回滚失败：%w", ext.Name(), err))
			}
		}
		if oldActive && s.RestartService != nil {
			if err := s.RestartService(reconciling); err != nil {
				restoreErr = errors.Join(restoreErr, fmt.Errorf("原服务重启失败：%w", err))
			}
		}
		return s.rollbackResult(cause, restoreErr)
	}

	s.Term.Step(2, 3, "备份并写入配置与元数据")
	if err := s.WriteConfigAtomic(candidate); err != nil {
		s.Term.StepDone(false)
		return err
	}
	if mutator != nil || !jsonx.Equal(metaSnapshot, metaCandidate) {
		if err := s.WriteMetaAtomic(metaCandidate); err != nil {
			s.Term.StepDone(false)
			// The metadata write is atomic and failed before replacement.
			return s.rollbackResult(fmt.Errorf("metadata 提交失败：%w", err), s.WriteConfigAtomic(configSnapshot))
		}
	}
	s.Term.StepDone(true)

	var applyErr error
	for _, ext := range s.Ext.All() {
		if err := ext.TxAfterWrite(txCtx); err != nil {
			applyErr = err
			break
		}
	}
	if applyErr == nil {
		if oldActive {
			s.Term.Step(3, 3, "重启 Xray 服务使变更生效")
			if s.RestartService != nil {
				if err := s.RestartService(reconciling); err != nil {
					applyErr = fmt.Errorf("重启 Xray 失败：%w", err)
				}
			}
		} else {
			s.Term.Step(3, 3, "检查服务状态")
		}
	}
	if applyErr == nil {
		for _, ext := range s.Ext.All() {
			if err := ext.TxAfterRestart(txCtx); err != nil {
				applyErr = err
				break
			}
		}
	}
	if applyErr != nil {
		s.Term.StepDone(false)
		return rollback(applyErr)
	}
	if oldActive {
		s.Term.StepDone(true)
	} else {
		s.Term.StepDone(true, "服务未运行，无需重启")
	}

	if (s.TrafficLockHeld || trafficLock != nil) && mutator != nil && s.TrafficMigrateRenamed != nil {
		var a1, a2, a3, a4 string
		if len(mutator.Args) > 0 {
			a1 = mutator.Args[0]
		}
		if len(mutator.Args) > 1 {
			a2 = mutator.Args[1]
		}
		if len(mutator.Args) > 2 {
			a3 = mutator.Args[2]
		}
		if len(mutator.Args) > 3 {
			a4 = mutator.Args[3]
		}
		if err := s.TrafficMigrateRenamed(mutator.Name, a1, a2, a3, a4); err != nil {
			return rollback(fmt.Errorf("流量记录迁移失败：%w", err))
		}
	}

	return nil
}

// CommitInboundSet commits a config change together with inbound metadata patch.
func (s *Store) CommitInboundSet(candidate map[string]any, tag, host string, metaPatch map[string]any) error {
	return s.Commit(candidate, &MetaMutator{
		Name:      "inbound_set",
		Tag:       tag,
		MetaPatch: metaPatch,
		Apply: func(meta map[string]any) error {
			ApplyInboundMetaPatch(meta, tag, host, metaPatch)
			return nil
		},
	})
}

// CommitInboundDelete commits an inbound deletion and strips its metadata/bindings.
func (s *Store) CommitInboundDelete(candidate map[string]any, tag string) error {
	return s.Commit(candidate, &MetaMutator{
		Name: "inbound_delete",
		Tag:  tag,
		Apply: func(meta map[string]any) error {
			ApplyInboundMetaDelete(meta, tag)
			return nil
		},
	})
}

// CommitInboundRename commits an inbound rename across config, metadata, and traffic records.
func (s *Store) CommitInboundRename(candidate map[string]any, oldTag, newTag string) error {
	return s.Commit(candidate, &MetaMutator{
		Name: "inbound_rename",
		Tag:  newTag,
		Args: []string{oldTag, newTag},
		Apply: func(meta map[string]any) error {
			s.ApplyInboundMetaRename(meta, oldTag, newTag)
			return nil
		},
	})
}

// CommitMetadata updates only xrayctl.meta.json atomically after validation.
func (s *Store) CommitMetadata(apply func(meta map[string]any) error) error {
	if err := s.Term.CheckAnswers(); err != nil {
		return err
	}
	if err := s.EnsureMeta(); err != nil {
		return err
	}
	snapshot, err := jsonx.ReadObject(s.Paths.MetaFile)
	if err != nil {
		return err
	}
	candidate := jsonx.Clone(snapshot)
	if err := apply(candidate); err != nil {
		return err
	}
	if err := ValidateMeta(candidate); err != nil {
		return err
	}
	if s.Preview {
		s.previewChanges(nil, nil, snapshot, candidate)
		return ErrPreview
	}
	if err := s.WriteMetaAtomic(candidate); err != nil {
		_ = s.WriteMetaAtomic(snapshot)
		return err
	}
	return nil
}

// CommitCandidateWithMetadata commits an already-prepared config and metadata pair.
func (s *Store) CommitCandidateWithMetadata(candidateCfg, candidateMeta map[string]any) error {
	return s.Commit(candidateCfg, &MetaMutator{
		Name: "replace_meta",
		Apply: func(meta map[string]any) error {
			for k := range meta {
				delete(meta, k)
			}
			for k, v := range jsonx.Clone(candidateMeta) {
				meta[k] = v
			}
			return nil
		},
	})
}

// Do not print whole configurations: they contain credentials.
func (s *Store) previewChanges(before, after, oldMeta, newMeta map[string]any) {
	for _, group := range []string{"inbounds", "outbounds"} {
		old := map[string]map[string]any{}
		for _, raw := range jsonx.Slice(before, group) {
			item, _ := raw.(map[string]any)
			old[jsonx.String(item, "tag")] = item
		}
		for _, raw := range jsonx.Slice(after, group) {
			item, _ := raw.(map[string]any)
			tag := jsonx.String(item, "tag")
			if jsonx.Equal(old[tag], item) {
				continue
			}
			action := "更新"
			if old[tag] == nil {
				action = "新增"
			}
			msg := fmt.Sprintf("将%s %s/%s", action, group, tag)
			if port, ok := jsonx.Int(item, "port"); ok {
				msg += fmt.Sprintf("，监听端口 %d", port)
			}
			s.Term.Info(msg)
		}
	}
	if !jsonx.Equal(oldMeta, newMeta) {
		s.Term.Info("将更新入站或管理元数据")
	}
}
