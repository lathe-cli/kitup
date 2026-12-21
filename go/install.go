package kitup

import (
	"iter"
	"os"
	"path/filepath"
)

func InstallBundledSkill(opts InstallOptions) (InstallReport, error) {
	return installOrPlan(opts, true)
}

func PlanBundledSkill(opts InstallOptions) (InstallReport, error) {
	return installOrPlan(opts, false)
}

func UpdateBundledSkill(opts InstallOptions) (InstallReport, error) {
	return InstallBundledSkill(opts)
}

func lifecycleTargets(opts StatusOptions) (iter.Seq2[InstalledTarget, string], []ReportError, error) {
	var targets []TargetGroup
	var errs []map[string]any
	if opts.AppID == "" {
		errs = []map[string]any{{"reason": "invalid-app-id"}}
	} else {
		var err error
		targets, errs, _, err = resolveInstallTargets(opts.BaseOptions, opts.Agents, opts.Scope, opts.SkillName, opts.AppID, nil, nil, false)
		if err != nil {
			return nil, nil, err
		}
	}
	return func(yield func(InstalledTarget, string) bool) {
		for _, target := range targets {
			meta, reason := inspectTarget(target.TargetDir, opts.AppID, opts.SkillName)
			if !yield(InstalledTarget{TargetResult: targetResult(target), Metadata: meta}, reason) {
				return
			}
		}
	}, reportErrors(errs), nil
}

func UninstallBundledSkill(opts UninstallOptions) (UninstallReport, error) {
	targets, errs, err := lifecycleTargets(StatusOptions(opts))
	if err != nil {
		return UninstallReport{}, err
	}
	report := UninstallReport{Removed: []TargetResult{}, Skipped: []TargetStatus{}, Conflicts: []TargetStatus{}, Errors: errs}
	for target, reason := range targets {
		result := target.TargetResult
		if reason == "missing" {
			report.Skipped = append(report.Skipped, withReason(result, reason))
			continue
		}
		if reason == "" {
			reason, err = removeManagedSkill(target.TargetDir, opts.AppID, opts.SkillName)
			if err != nil {
				return report, err
			}
		}
		if reason != "" {
			report.Conflicts = append(report.Conflicts, withReason(result, reason))
		} else {
			report.Removed = append(report.Removed, result)
		}
	}
	return report, nil
}

func StatusBundledSkill(opts StatusOptions) (StatusReport, error) {
	targets, errs, err := lifecycleTargets(opts)
	if err != nil {
		return StatusReport{}, err
	}
	report := StatusReport{Installed: []InstalledTarget{}, Missing: []TargetResult{}, Conflicts: []TargetStatus{}, Errors: errs}
	for target, reason := range targets {
		if reason == "" {
			reason = entryReason(target.TargetDir)
		}
		switch reason {
		case "missing":
			report.Missing = append(report.Missing, target.TargetResult)
		case "":
			report.Installed = append(report.Installed, target)
		default:
			report.Conflicts = append(report.Conflicts, withReason(target.TargetResult, reason))
		}
	}
	return report, nil
}

func installOrPlan(opts InstallOptions, write bool) (InstallReport, error) {
	prepared, err := prepareInstall(opts, nil)
	if err != nil {
		return InstallReport{}, err
	}
	return prepared.run(write)
}

type preparedInstall struct {
	githubSource                   string
	bundle                         normalizedSkillBundle
	metadata                       InstalledMetadata
	targets                        []TargetGroup
	refreshRoots                   map[string]string
	errors                         []map[string]any
	explicit, force, installedOnly bool
}

func prepareInstall(opts InstallOptions, hosts []Host) (preparedInstall, error) {
	if opts.AppID == "" {
		return preparedInstall{errors: []map[string]any{{"reason": "invalid-app-id"}}}, nil
	}
	if opts.InstalledOnly && opts.Force {
		return preparedInstall{errors: []map[string]any{{"reason": "installed-only-force"}}}, nil
	}
	bundle, bundleMeta, err := resolveSkillBundle(opts.SkillBundle)
	if err != nil {
		reason := "invalid-skill-bundle"
		if opts.SkillBundle.kind == "github" {
			reason = "bundle-resolve-failed"
		}
		return preparedInstall{errors: []map[string]any{{"reason": reason}}}, nil
	}
	skill := validateNormalizedSkill(bundle)
	if !skill.Valid {
		return preparedInstall{errors: []map[string]any{{"reason": skill.ErrorCode}}}, nil
	}
	hash := contentHash(bundle)
	refreshRoots := map[string]string{}
	targets, errs, _, err := resolveInstallTargets(opts.BaseOptions, opts.Agents, opts.Scope, skill.SkillName, opts.AppID, refreshRoots, hosts, opts.InstalledOnly)
	if err != nil {
		return preparedInstall{}, err
	}
	return preparedInstall{
		githubSource: bundleMeta.GitHubSource,
		bundle:       bundle, metadata: newInstalledMetadata(opts.AppID, skill.SkillName, hash, bundleMeta),
		targets: targets, refreshRoots: refreshRoots, errors: errs, explicit: bundleMeta.Explicit, force: opts.Force, installedOnly: opts.InstalledOnly,
	}, nil
}

func directDirectories(base, dir string) bool {
	for ; dir != base; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if filepath.Dir(dir) == dir || (err != nil && !os.IsNotExist(err)) || (err == nil && !info.IsDir()) {
			return false
		}
	}
	return true
}

func (p preparedInstall) isDirectCopy(base, target, hash string) bool {
	metadata := filepath.Join(target, ".kitup.json")
	info, err := os.Lstat(metadata)
	if err != nil || !info.Mode().IsRegular() || !directDirectories(base, target) {
		return false
	}
	if hash != p.metadata.Hash {
		return true
	}
	if !hasSingleLink(metadata, info) {
		return false
	}
	for _, file := range p.bundle.Files {
		path := filepath.Join(target, filepath.FromSlash(file.Path))
		if !directDirectories(target, filepath.Dir(path)) {
			return false
		}
		if stat, err := os.Lstat(path); err == nil && stat.Mode().IsRegular() && modeDiffers(stat.Mode(), file.Mode) && !hasSingleLink(path, stat) {
			return false
		}
	}
	return true
}

func (p preparedInstall) run(write bool) (InstallReport, error) {
	report := emptyInstallReport(p.errors)
	for _, target := range p.targets {
		var err error
		result := targetResult(target)
		meta, reason := inspectTarget(target.TargetDir, p.metadata.AppID, p.metadata.SkillName)
		base, refresh := p.refreshRoots[target.TargetDir]
		if refresh && !p.isDirectCopy(base, target.TargetDir, meta.Hash) {
			report.Conflicts = append(report.Conflicts, withReason(result, "unmanaged"))
			continue
		}
		if p.installedOnly && reason == "missing" {
			report.Skipped = append(report.Skipped, withReason(result, "missing"))
			continue
		}
		if reason != "" && reason != "missing" && (p.installedOnly || refresh || !p.force) {
			report.Conflicts = append(report.Conflicts, withReason(result, reason))
			continue
		}
		if reason == "" {
			entry := entryReason(target.TargetDir)
			if entry == "unmanaged" || (entry == "missing" && !refresh) {
				report.Conflicts = append(report.Conflicts, withReason(result, "unmanaged"))
				continue
			}
		}
		updateReason := "content-changed"
		if reason == "" && meta.Hash == p.metadata.Hash {
			var repaired bool
			repaired, err = repairSkillBundle(p.bundle, target.TargetDir, write, refresh)
			metadataChanged := p.explicit && !installedMetadataEqual(meta, p.metadata)
			if err == nil && !repaired && !metadataChanged {
				report.Skipped = append(report.Skipped, withReason(result, "unchanged"))
				continue
			}
			if repaired {
				updateReason = "repair"
			} else {
				updateReason = "metadata-changed"
			}
			if err == nil && write {
				err = writeMetadata(target.TargetDir, p.metadata)
			}
		} else if write {
			err = writeManagedSkill(p.bundle, target.TargetDir, p.metadata, reason != "missing")
		}
		if err != nil {
			if write {
				report.Errors = append(report.Errors, ReportError{Reason: "write-failed", Value: target.TargetDir, HostID: result.HostID, SkillName: target.SkillName})
			}
			return report, err
		}
		if reason == "missing" {
			report.Installed = append(report.Installed, result)
		} else {
			report.Updated = append(report.Updated, withReason(result, updateReason))
		}
	}
	return report, nil
}

func targetResult(target TargetGroup) TargetResult {
	result := TargetResult{SkillName: target.SkillName, TargetDir: target.TargetDir}
	if len(target.HostIDs) == 1 {
		result.HostID = target.HostIDs[0]
	} else {
		result.HostIDs = target.HostIDs
	}
	return result
}

func withReason(result TargetResult, reason string) TargetStatus {
	return TargetStatus{TargetResult: result, Reason: reason}
}

func emptyInstallReport(errs []map[string]any) InstallReport {
	return InstallReport{
		Installed: []TargetResult{},
		Updated:   []TargetStatus{},
		Skipped:   []TargetStatus{},
		Conflicts: []TargetStatus{},
		Errors:    reportErrors(errs),
	}
}

func reportErrors(errs []map[string]any) []ReportError {
	if errs == nil {
		return []ReportError{}
	}
	result := make([]ReportError, 0, len(errs))
	for _, err := range errs {
		result = append(result, ReportError{
			Agent:     stringField(err, "agent"),
			Flag:      stringField(err, "flag"),
			HostID:    stringField(err, "hostId"),
			Reason:    stringField(err, "reason"),
			Scope:     Scope(stringField(err, "scope")),
			SkillName: stringField(err, "skillName"),
			Value:     stringField(err, "value"),
		})
	}
	return result
}

func stringField(value map[string]any, key string) string {
	if text, ok := value[key].(string); ok {
		return text
	}
	return ""
}
