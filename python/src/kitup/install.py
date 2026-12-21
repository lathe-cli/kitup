from __future__ import annotations

from collections.abc import Iterator
from dataclasses import asdict, dataclass
import os
import stat
import shutil
import tempfile
from pathlib import Path

from ._metadata import (
    _installed_metadata,
    _installed_metadata_dict,
    _metadata_text,
    ownership_conflict,
    read_install_metadata,
    write_install_metadata,
)
from .bundle import (
    _resolve_bundle_and_metadata,
    _is_github_bundle,
    copy_normalized_bundle,
    compute_normalized_bundle_content_hash,
    validate_normalized_skill_bundle,
)
from .hosts import _resolve_install_targets_with_errors
from .types import (
    BundleFile,
    Host,
    InstalledMetadata,
    InstalledTarget,
    InstallOptions,
    InstallReport,
    KitupError,
    StatusOptions,
    StatusReport,
    TargetError,
    TargetGroup,
    TargetResult,
    TargetStatus,
    UninstallOptions,
    UninstallReport,
)


def target_result(target: TargetGroup) -> TargetResult:
    hosts = (
        {"host_id": target.host_ids[0]}
        if len(target.host_ids) == 1
        else {"host_ids": list(target.host_ids)}
    )
    return TargetResult(
        skill_name=target.skill_name, target_dir=target.target_dir, **hosts
    )


def target_status(target: TargetGroup, reason: str) -> TargetStatus:
    return TargetStatus(**asdict(target_result(target)), reason=reason)


def plan_bundled_skill(options: InstallOptions) -> InstallReport:
    return _run_install(_prepare_install(options), write=False)


def install_bundled_skill(options: InstallOptions) -> InstallReport:
    return _run_install(_prepare_install(options), write=True)


def update_bundled_skill(options: InstallOptions) -> InstallReport:
    return install_bundled_skill(options)


def write_managed_bundle(
    target_dir: Path,
    *,
    files: list[BundleFile],
    metadata: dict[str, object],
    replace: bool,
) -> None:
    target_dir.parent.mkdir(parents=True, exist_ok=True)
    staged_dir = Path(
        tempfile.mkdtemp(
            prefix=f".{target_dir.name}.kitup-",
            dir=target_dir.parent,
        )
    )
    backup_dir: Path | None = None
    try:
        staged_dir.chmod(0o755)
        copy_normalized_bundle(files, staged_dir)
        write_install_metadata(staged_dir, metadata)
        if replace and target_dir.exists():
            backup_dir = Path(
                tempfile.mkdtemp(
                    prefix=f".{target_dir.name}.kitup-old-",
                    dir=target_dir.parent,
                )
            )
            backup_dir.rmdir()
            target_dir.replace(backup_dir)
            staged_dir.replace(target_dir)
            shutil.rmtree(backup_dir)
            return
        staged_dir.replace(target_dir)
    except Exception:
        if backup_dir is not None and backup_dir.exists() and not target_dir.exists():
            backup_dir.replace(target_dir)
        shutil.rmtree(staged_dir, ignore_errors=True)
        raise


@dataclass(frozen=True)
class _PreparedInstall:
    files: list[BundleFile]
    metadata: dict[str, object]
    targets: list[TargetGroup]
    refresh_roots: dict[Path, Path]
    errors: list[TargetError]
    explicit: bool
    force: bool
    installed_only: bool
    github_source: str | None


def _prepare_install(
    options: InstallOptions, hosts: list[Host] | None = None
) -> _PreparedInstall | InstallReport:
    if not options.app_id:
        return InstallReport(errors=[TargetError(reason="invalid-app-id")])
    if options.installed_only and options.force:
        return InstallReport(errors=[TargetError(reason="installed-only-force")])
    try:
        normalized, bundle_metadata = _resolve_bundle_and_metadata(
            options.skill_bundle, cwd=options.base.cwd
        )
    except Exception:
        reason = (
            "bundle-resolve-failed"
            if _is_github_bundle(options.skill_bundle)
            else "invalid-skill-bundle"
        )
        return InstallReport(errors=[TargetError(reason=reason)])
    info = validate_normalized_skill_bundle(normalized)
    if not info.valid or not info.skill_name:
        return InstallReport(
            errors=[TargetError(reason=info.error_code or "invalid-skill-bundle")]
        )
    digest = compute_normalized_bundle_content_hash(normalized)
    desired = _installed_metadata_dict(
        app_id=options.app_id,
        skill_name=info.skill_name,
        digest=digest,
        metadata=bundle_metadata,
    )
    refresh_roots: dict[Path, Path] = {}
    targets, errors = _resolve_install_targets_with_errors(
        options.base,
        options.agents,
        options.scope,
        info.skill_name,
        hosts=hosts,
        refresh_roots=refresh_roots,
        app_id=options.app_id,
        installed_only=options.installed_only,
    )
    return _PreparedInstall(
        normalized.files,
        desired,
        targets,
        refresh_roots,
        errors,
        bool(bundle_metadata.get("explicit")),
        options.force,
        options.installed_only,
        _metadata_text(bundle_metadata, "github_source"),
    )


def _direct_directories(base: Path, directory: Path) -> bool:
    while directory != base:
        if directory.parent == directory:
            return False
        try:
            if not stat.S_ISDIR(directory.lstat().st_mode):
                return False
        except FileNotFoundError:
            pass
        directory = directory.parent
    return True


def _mode_differs(actual: int, desired: int) -> bool:
    return bool((actual ^ desired) & (0o200 if os.name == "nt" else 0o777))


def _is_direct_copy(base: Path, target: Path, files: list[BundleFile] | None) -> bool:
    try:
        metadata = (target / ".kitup.json").lstat()
        if not stat.S_ISREG(metadata.st_mode) or not _direct_directories(base, target):
            return False
        if files is None:
            return True
        if metadata.st_nlink != 1:
            return False
        for file in files:
            path = target / file.path
            if not _direct_directories(target, path.parent):
                return False
            try:
                info = path.lstat()
            except FileNotFoundError:
                continue
            if (
                stat.S_ISREG(info.st_mode)
                and _mode_differs(info.st_mode, file.mode)
                and info.st_nlink != 1
            ):
                return False
        return True
    except OSError:
        return False


def _run_install(
    prepared: _PreparedInstall | InstallReport, *, write: bool
) -> InstallReport:
    if isinstance(prepared, InstallReport):
        return prepared
    desired = prepared.metadata
    report = InstallReport(errors=prepared.errors.copy())
    for target in prepared.targets:
        target_dir = Path(target.target_dir)
        metadata = read_install_metadata(target_dir)
        exists = target_dir.exists()
        base = prepared.refresh_roots.get(target_dir)
        same_hash = metadata.get("hash") == desired["hash"] if metadata else False
        if base is not None and not _is_direct_copy(
            base, target_dir, prepared.files if same_hash else None
        ):
            report.conflicts.append(target_status(target, "unmanaged"))
            continue
        if prepared.installed_only and not exists:
            report.skipped.append(target_status(target, "missing"))
            continue
        conflict = ownership_conflict(
            metadata, str(desired["appId"]), target.skill_name
        )
        if (
            exists
            and conflict
            and (prepared.installed_only or base is not None or not prepared.force)
        ):
            report.conflicts.append(target_status(target, conflict))
            continue
        if exists and not conflict:
            entry = _entry_reason(target_dir)
            if entry == "unmanaged" or (entry == "missing" and base is None):
                report.conflicts.append(target_status(target, "unmanaged"))
                continue
        update_reason = "content-changed"
        try:
            if exists and not conflict and same_hash:
                repaired = _repair_bundle(
                    prepared.files,
                    target_dir,
                    write=write,
                    can_restore=base is not None,
                )
                metadata_changed = prepared.explicit and metadata != desired
                if not repaired and not metadata_changed:
                    report.skipped.append(target_status(target, "unchanged"))
                    continue
                update_reason = "repair" if repaired else "metadata-changed"
                if write:
                    write_install_metadata(target_dir, desired)
            elif write:
                write_managed_bundle(
                    target_dir, files=prepared.files, metadata=desired, replace=exists
                )
        except OSError as error:
            if not write:
                raise
            report.errors.append(
                TargetError(
                    reason="write-failed",
                    value=target.target_dir,
                    skill_name=target.skill_name,
                    host_id=target_result(target).host_id,
                )
            )
            error.report = report
            raise
        if exists:
            report.updated.append(target_status(target, update_reason))
        else:
            report.installed.append(target_result(target))
    return report


def _entry_reason(directory: Path) -> str | None:
    try:
        return (
            None
            if stat.S_ISREG((directory / "SKILL.md").lstat().st_mode)
            else "unmanaged"
        )
    except FileNotFoundError:
        return "missing"
    except OSError:
        return "unmanaged"


def _repair_bundle(
    files: list[BundleFile], target_dir: Path, *, write: bool, can_restore: bool
) -> bool:
    repaired = False
    for file in files:
        destination = target_dir / file.path
        try:
            mode = destination.lstat().st_mode
        except FileNotFoundError:
            if file.path == "SKILL.md":
                if not can_restore:
                    raise
                repaired = True
                if write:
                    with tempfile.TemporaryDirectory(dir=target_dir) as tmp:
                        source = Path(tmp) / file.path
                        source.write_bytes(file.bytes)
                        source.chmod(file.mode)
                        destination.hardlink_to(source)
            continue
        if stat.S_ISREG(mode) and _mode_differs(mode, file.mode):
            repaired = True
            if write:
                destination.chmod(file.mode)
    return repaired


def _owned_targets(
    options: StatusOptions | UninstallOptions, report: StatusReport | UninstallReport
) -> Iterator[tuple[TargetGroup, dict[str, object] | None]]:
    if not options.app_id:
        report.errors.append(TargetError(reason="invalid-app-id"))
        return
    targets, errors = _resolve_install_targets_with_errors(
        options.base,
        options.agents,
        options.scope,
        options.skill_name,
        app_id=options.app_id,
    )
    report.errors.extend(errors)
    for target in targets:
        directory = Path(target.target_dir)
        metadata = read_install_metadata(directory)
        if not directory.exists():
            yield target, None
        elif conflict := ownership_conflict(
            metadata, options.app_id, options.skill_name
        ):
            report.conflicts.append(target_status(target, conflict))
        else:
            yield target, metadata


def uninstall_bundled_skill(options: UninstallOptions) -> UninstallReport:
    report = UninstallReport()
    for target, metadata in _owned_targets(options, report):
        if metadata is None:
            report.skipped.append(target_status(target, "missing"))
            continue
        reason = _remove_managed_skill(
            Path(target.target_dir),
            app_id=options.app_id,
            skill_name=options.skill_name,
        )
        if reason is not None:
            report.conflicts.append(target_status(target, reason))
        else:
            report.removed.append(target_result(target))
    return report


def status_bundled_skill(options: StatusOptions) -> StatusReport:
    report = StatusReport()
    for target, metadata in _owned_targets(options, report):
        result = target_result(target)
        reason = _entry_reason(Path(target.target_dir)) if metadata else None
        if metadata is None or reason == "missing":
            report.missing.append(result)
        elif reason:
            report.conflicts.append(target_status(target, reason))
        else:
            report.installed.append(
                InstalledTarget(
                    **asdict(result), metadata=_installed_metadata(metadata)
                )
            )
    return report


def read_installed_metadata(
    target_dir: str | Path,
) -> InstalledMetadata | None:
    target = Path(target_dir)
    if not target.exists():
        return None
    metadata = read_install_metadata(target)
    if metadata is None:
        raise KitupError("unmanaged install metadata")
    return _installed_metadata(metadata)


def _remove_managed_skill(
    target_dir: Path, *, app_id: str, skill_name: str
) -> str | None:
    quarantine = Path(
        tempfile.mkdtemp(
            prefix=f".{target_dir.name}.kitup-uninstall-",
            dir=target_dir.parent,
        )
    )
    quarantine.rmdir()
    target_dir.replace(quarantine)
    metadata = read_install_metadata(quarantine)
    reason = ownership_conflict(metadata, app_id, skill_name)
    if reason is not None:
        if target_dir.exists():
            raise KitupError(f"cannot restore changed install: {target_dir}")
        quarantine.replace(target_dir)
        return reason
    shutil.rmtree(quarantine)
    return None
