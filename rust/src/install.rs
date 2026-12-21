use crate::bundle::{
    content_hash, is_github_bundle, mode_bits, resolve_skill_bundle, set_mode,
    validate_normalized_skill, NormalizedSkillBundle,
};
use crate::hosts::resolve_install_targets_for_lifecycle;
use crate::metadata::{installed_metadata, read_metadata, write_metadata, MetadataState};
use crate::types::*;
use serde_json::{json, Value};
use std::collections::HashMap;
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};

#[derive(Debug)]
pub struct InstallWriteError {
    pub source: io::Error,
    pub report: InstallReport,
    pub workflow: Option<InstallWorkflowReport>,
}

impl std::fmt::Display for InstallWriteError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        std::fmt::Display::fmt(&self.source, f)
    }
}

impl std::error::Error for InstallWriteError {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        Some(&self.source)
    }
}

pub fn install_bundled_skill(options: &InstallOptions) -> io::Result<InstallReport> {
    run_install(&prepare_install(options, None)?, true)
}

pub fn plan_bundled_skill(options: &InstallOptions) -> io::Result<InstallReport> {
    run_install(&prepare_install(options, None)?, false)
}

pub fn update_bundled_skill(options: &InstallOptions) -> io::Result<InstallReport> {
    install_bundled_skill(options)
}

fn lifecycle_targets<'a>(
    base: &BaseOptions,
    agents: &AgentSelector,
    scope: Scope,
    skill_name: &'a str,
    app_id: &'a str,
    errors: &mut Vec<ReportError>,
) -> io::Result<impl Iterator<Item = (TargetResult, MetadataState)> + 'a> {
    let targets = if app_id.is_empty() {
        *errors = report_errors(vec![json!({"reason": "invalid-app-id"})]);
        vec![]
    } else {
        let (targets, issues, _) = resolve_install_targets_for_lifecycle(
            base,
            agents,
            scope,
            skill_name,
            Some(app_id),
            None,
            None,
            false,
        )?;
        *errors = report_errors(issues);
        targets
    };
    Ok(targets.into_iter().map(move |target| {
        let state = read_metadata(&target.target_dir).for_owner(app_id, skill_name);
        (target_result(&target), state)
    }))
}

pub fn uninstall_bundled_skill(options: &UninstallOptions) -> io::Result<UninstallReport> {
    let mut report = UninstallReport::default();
    for (result, state) in lifecycle_targets(
        &options.base,
        &options.agents,
        options.scope,
        &options.skill_name,
        &options.app_id,
        &mut report.errors,
    )? {
        match state {
            MetadataState::Missing => report.skipped.push(with_reason(result, "missing")),
            MetadataState::Conflict(reason) => report.conflicts.push(with_reason(result, reason)),
            MetadataState::Managed(_) => {
                if let Some(reason) =
                    remove_managed_skill(&result.target_dir, &options.app_id, &options.skill_name)?
                {
                    report.conflicts.push(with_reason(result, &reason));
                    continue;
                }
                report.removed.push(result);
            }
        }
    }
    Ok(report)
}

pub fn status_bundled_skill(options: &StatusOptions) -> io::Result<StatusReport> {
    let mut report = StatusReport::default();
    for (result, state) in lifecycle_targets(
        &options.base,
        &options.agents,
        options.scope,
        &options.skill_name,
        &options.app_id,
        &mut report.errors,
    )? {
        match state {
            MetadataState::Missing => report.missing.push(result),
            MetadataState::Conflict(reason) => report.conflicts.push(with_reason(result, reason)),
            MetadataState::Managed(metadata) => match entry_reason(&result.target_dir) {
                Some("missing") => report.missing.push(result),
                Some(reason) => report.conflicts.push(with_reason(result, reason)),
                None => report.installed.push(InstalledTarget {
                    target: result,
                    metadata: *metadata,
                }),
            },
        }
    }
    Ok(report)
}

pub(crate) struct PreparedInstall {
    pub(crate) github_source: Option<String>,
    bundle: NormalizedSkillBundle,
    pub(crate) metadata: InstalledMetadata,
    pub(crate) targets: Vec<TargetGroup>,
    refresh_roots: HashMap<PathBuf, PathBuf>,
    errors: Vec<Value>,
    explicit: bool,
    force: bool,
    installed_only: bool,
}

pub(crate) fn prepare_install(
    options: &InstallOptions,
    hosts: Option<Vec<Host>>,
) -> io::Result<Result<PreparedInstall, Value>> {
    if options.app_id.is_empty() {
        return Ok(Err(json!({ "reason": "invalid-app-id" })));
    }
    if options.installed_only && options.force {
        return Ok(Err(json!({ "reason": "installed-only-force" })));
    }
    let (bundle, bundle_metadata) = match resolve_skill_bundle(&options.skill_bundle) {
        Ok(value) => value,
        Err(_) => {
            let reason = if is_github_bundle(&options.skill_bundle) {
                "bundle-resolve-failed"
            } else {
                "invalid-skill-bundle"
            };
            return Ok(Err(json!({ "reason": reason })));
        }
    };
    let skill = validate_normalized_skill(&bundle);
    if !skill.valid {
        return Ok(Err(json!({ "reason": skill.error_code })));
    }
    let skill_name = skill.skill_name.unwrap();
    let metadata = installed_metadata(
        &options.app_id,
        &skill_name,
        &content_hash(&bundle),
        &bundle_metadata,
    );
    let mut refresh_roots = HashMap::new();
    let (targets, errors, _) = resolve_install_targets_for_lifecycle(
        &options.base,
        &options.agents,
        options.scope,
        &skill_name,
        Some(&options.app_id),
        Some(&mut refresh_roots),
        hosts,
        options.installed_only,
    )?;
    Ok(Ok(PreparedInstall {
        github_source: bundle_metadata.github_source,
        bundle,
        metadata,
        targets,
        refresh_roots,
        errors,
        explicit: bundle_metadata.explicit,
        force: options.force,
        installed_only: options.installed_only,
    }))
}

fn direct_directories(base: &Path, mut dir: &Path) -> bool {
    while dir != base {
        match dir.symlink_metadata() {
            Ok(info) if info.is_dir() => (),
            Err(error) if error.kind() == io::ErrorKind::NotFound => (),
            _ => return false,
        }
        let Some(parent) = dir.parent() else {
            return false;
        };
        dir = parent;
    }
    true
}

fn mode_differs(info: &fs::Metadata, desired: u32) -> bool {
    let mask = if cfg!(windows) { 0o200 } else { 0o777 };
    mode_bits(info).is_some_and(|mode| (mode ^ desired) & mask != 0)
}

#[cfg(unix)]
fn single_link(_path: &Path, info: &fs::Metadata) -> bool {
    use std::os::unix::fs::MetadataExt;
    info.nlink() == 1
}

#[cfg(windows)]
fn single_link(path: &Path, _info: &fs::Metadata) -> bool {
    fs::File::open(path)
        .and_then(winapi_util::file::information)
        .is_ok_and(|info| info.number_of_links() == 1)
}

fn is_direct_copy(base: &Path, target: &Path, bundle: Option<&NormalizedSkillBundle>) -> bool {
    let Ok(metadata) = target.join(".kitup.json").symlink_metadata() else {
        return false;
    };
    if !metadata.is_file() || !direct_directories(base, target) {
        return false;
    }
    let Some(bundle) = bundle else { return true };
    #[cfg(unix)]
    use std::os::unix::fs::MetadataExt;
    #[cfg(unix)]
    if metadata.nlink() != 1 {
        return false;
    }
    for path in bundle.keys() {
        let dest = target.join(path);
        if !dest
            .parent()
            .is_some_and(|dir| direct_directories(target, dir))
        {
            return false;
        }
        #[cfg(any(unix, windows))]
        if let Ok(info) = dest.symlink_metadata() {
            if info.is_file()
                && mode_differs(&info, bundle[path].mode)
                && !single_link(&dest, &info)
            {
                return false;
            }
        }
    }
    true
}

fn replace_metadata(target: &Path, metadata: &InstalledMetadata) -> io::Result<()> {
    let tmp = make_staging_dir(target)?;
    let result = write_metadata(&tmp, metadata)
        .and_then(|()| fs::rename(tmp.join(".kitup.json"), target.join(".kitup.json")));
    let _ = fs::remove_dir_all(tmp);
    result
}

pub(crate) fn run_install(
    prepared: &Result<PreparedInstall, Value>,
    write: bool,
) -> io::Result<InstallReport> {
    let prepared = match prepared {
        Ok(value) => value,
        Err(error) => return Ok(install_report(vec![error.clone()])),
    };
    let metadata = &prepared.metadata;
    let mut report = install_report(prepared.errors.clone());
    for target in &prepared.targets {
        let result = target_result(target);
        let state =
            read_metadata(&target.target_dir).for_owner(&metadata.app_id, &metadata.skill_name);
        let base = prepared.refresh_roots.get(&target.target_dir);
        let same_hash =
            matches!(&state, MetadataState::Managed(previous) if previous.hash == metadata.hash);
        if base.is_some_and(|base| {
            !is_direct_copy(
                base,
                &target.target_dir,
                same_hash.then_some(&prepared.bundle),
            )
        }) {
            report.conflicts.push(with_reason(result, "unmanaged"));
            continue;
        }
        if prepared.installed_only && matches!(state, MetadataState::Missing) {
            report.skipped.push(with_reason(result, "missing"));
            continue;
        }
        if let MetadataState::Conflict(reason) = &state {
            if prepared.installed_only || base.is_some() || !prepared.force {
                report.conflicts.push(with_reason(result, reason));
                continue;
            }
        }
        if matches!(state, MetadataState::Managed(_)) {
            let entry = entry_reason(&target.target_dir);
            if entry == Some("unmanaged") || (entry == Some("missing") && base.is_none()) {
                report.conflicts.push(with_reason(result, "unmanaged"));
                continue;
            }
        }
        let outcome = (|| -> io::Result<()> {
            match state {
                MetadataState::Managed(previous) if same_hash => {
                    let repaired = repair_skill_bundle(
                        &prepared.bundle,
                        &target.target_dir,
                        write,
                        base.is_some(),
                    )?;
                    let metadata_changed = prepared.explicit && previous.as_ref() != metadata;
                    if repaired || metadata_changed {
                        if write {
                            if base.is_some() && cfg!(not(unix)) {
                                replace_metadata(&target.target_dir, metadata)?;
                            } else {
                                write_metadata(&target.target_dir, metadata)?;
                            }
                        }
                        let update_reason = if repaired {
                            "repair"
                        } else {
                            "metadata-changed"
                        };
                        report.updated.push(with_reason(result, update_reason));
                    } else {
                        report.skipped.push(with_reason(result, "unchanged"));
                    }
                }
                state => {
                    let replace = !matches!(state, MetadataState::Missing);
                    if write {
                        write_managed_skill(
                            &prepared.bundle,
                            &target.target_dir,
                            metadata,
                            replace,
                        )?;
                    }
                    if replace {
                        report.updated.push(with_reason(result, "content-changed"));
                    } else {
                        report.installed.push(result);
                    }
                }
            }
            Ok(())
        })();
        if let Err(source) = outcome {
            if !write {
                return Err(source);
            }
            report.errors.push(ReportError {
                reason: "write-failed".into(),
                value: Some(target.target_dir.to_string_lossy().into_owned()),
                host_id: target_result(target).host_id,
                skill_name: Some(target.skill_name.clone()),
                ..ReportError::default()
            });
            return Err(io::Error::new(
                source.kind(),
                InstallWriteError {
                    source,
                    report,
                    workflow: None,
                },
            ));
        }
    }
    Ok(report)
}

fn write_managed_skill(
    bundle: &NormalizedSkillBundle,
    target_dir: &Path,
    metadata: &InstalledMetadata,
    replace: bool,
) -> io::Result<()> {
    let tmp = make_staging_dir(target_dir)?;
    let backup = PathBuf::from(format!("{}-backup", tmp.display()));
    let result = (|| {
        copy_skill_bundle(bundle, &tmp)?;
        write_metadata(&tmp, metadata)?;
        if replace {
            fs::rename(target_dir, &backup)?;
        }
        if let Err(error) = fs::rename(&tmp, target_dir) {
            if replace && !target_dir.exists() && backup.exists() {
                let _ = fs::rename(&backup, target_dir);
            }
            return Err(error);
        }
        if replace {
            fs::remove_dir_all(&backup)?;
        }
        Ok(())
    })();
    if result.is_err() {
        let _ = fs::remove_dir_all(&tmp);
    }
    result
}

static STAGING_COUNTER: AtomicU64 = AtomicU64::new(0);

fn make_staging_dir(target_dir: &Path) -> io::Result<PathBuf> {
    let parent = target_dir.parent().ok_or_else(|| {
        io::Error::new(io::ErrorKind::InvalidInput, "install target has no parent")
    })?;
    fs::create_dir_all(parent)?;
    let name = target_dir
        .file_name()
        .ok_or_else(|| io::Error::new(io::ErrorKind::InvalidInput, "install target has no name"))?
        .to_string_lossy();
    loop {
        let candidate = parent.join(format!(
            ".{name}.kitup-{}-{}",
            std::process::id(),
            STAGING_COUNTER.fetch_add(1, Ordering::Relaxed)
        ));
        match fs::create_dir(&candidate) {
            Ok(()) => {
                if let Err(error) = set_mode(&candidate, 0o755) {
                    let _ = fs::remove_dir_all(&candidate);
                    return Err(error);
                }
                return Ok(candidate);
            }
            Err(error) if error.kind() == io::ErrorKind::AlreadyExists => continue,
            Err(error) => return Err(error),
        }
    }
}

fn remove_managed_skill(
    target_dir: &Path,
    app_id: &str,
    skill_name: &str,
) -> io::Result<Option<String>> {
    let quarantine = make_staging_dir(target_dir)?;
    fs::remove_dir(&quarantine)?;
    fs::rename(target_dir, &quarantine)?;
    let reason = match read_metadata(&quarantine).for_owner(app_id, skill_name) {
        MetadataState::Managed(_) => {
            fs::remove_dir_all(quarantine)?;
            return Ok(None);
        }
        MetadataState::Conflict(reason) => reason,
        MetadataState::Missing => "unmanaged",
    };
    if target_dir.exists() {
        return Err(io::Error::new(
            io::ErrorKind::AlreadyExists,
            format!("cannot restore changed install: {}", target_dir.display()),
        ));
    }
    fs::rename(&quarantine, target_dir)?;
    Ok(Some(reason.into()))
}

fn copy_skill_bundle(bundle: &NormalizedSkillBundle, dest: &Path) -> io::Result<()> {
    fs::create_dir_all(dest)?;
    for (path, file) in bundle {
        let to = dest.join(path.replace('/', std::path::MAIN_SEPARATOR_STR));
        if let Some(parent) = to.parent() {
            fs::create_dir_all(parent)?;
        }
        fs::write(&to, &file.contents)?;
        set_mode(&to, file.mode)?;
    }
    Ok(())
}

fn entry_reason(dir: &Path) -> Option<&'static str> {
    match dir.join("SKILL.md").symlink_metadata() {
        Ok(info) if info.is_file() => None,
        Err(e) if e.kind() == io::ErrorKind::NotFound => Some("missing"),
        _ => Some("unmanaged"),
    }
}

fn repair_skill_bundle(
    bundle: &NormalizedSkillBundle,
    dest: &Path,
    write: bool,
    can_restore: bool,
) -> io::Result<bool> {
    let mut repaired = false;
    for (path, file) in bundle {
        let to = dest.join(path.replace('/', std::path::MAIN_SEPARATOR_STR));
        let metadata = match fs::symlink_metadata(&to) {
            Ok(metadata) => metadata,
            Err(error) if error.kind() == io::ErrorKind::NotFound => {
                if path == "SKILL.md" {
                    if !can_restore {
                        return Err(error);
                    }
                    repaired = true;
                    if write {
                        let tmp = make_staging_dir(&to)?;
                        let src = tmp.join(path);
                        let result = fs::write(&src, &file.contents)
                            .and_then(|()| set_mode(&src, file.mode))
                            .and_then(|()| fs::hard_link(&src, &to));
                        let cleanup = fs::remove_dir_all(tmp);
                        result?;
                        cleanup?;
                    }
                }
                continue;
            }
            Err(error) => return Err(error),
        };
        if metadata.is_file() && mode_differs(&metadata, file.mode) {
            repaired = true;
            if write {
                set_mode(&to, file.mode)?;
            }
        }
    }
    Ok(repaired)
}

fn target_result(target: &TargetGroup) -> TargetResult {
    let single = target.host_ids.len() == 1;
    TargetResult {
        host_id: single.then(|| target.host_ids[0].clone()),
        host_ids: if single {
            vec![]
        } else {
            target.host_ids.clone()
        },
        skill_name: target.skill_name.clone(),
        target_dir: target.target_dir.clone(),
    }
}

fn with_reason(target: TargetResult, reason: &str) -> TargetStatus {
    TargetStatus {
        target,
        reason: reason.to_string(),
    }
}

fn install_report(errors: Vec<Value>) -> InstallReport {
    InstallReport {
        errors: report_errors(errors),
        ..InstallReport::default()
    }
}

fn report_errors(errors: Vec<Value>) -> Vec<ReportError> {
    errors
        .into_iter()
        .map(|error| ReportError {
            agent: string_value(&error, "agent"),
            flag: string_value(&error, "flag"),
            host_id: string_value(&error, "hostId"),
            reason: string_value(&error, "reason").unwrap_or_default(),
            scope: string_value(&error, "scope"),
            skill_name: string_value(&error, "skillName"),
            value: string_value(&error, "value"),
        })
        .collect()
}

fn string_value(value: &Value, key: &str) -> Option<String> {
    value.get(key).and_then(Value::as_str).map(String::from)
}
