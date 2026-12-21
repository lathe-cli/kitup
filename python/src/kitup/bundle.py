from __future__ import annotations

import hashlib
import os
import re
from dataclasses import dataclass
from pathlib import Path

import yaml

try:
    from importlib.resources.abc import Traversable
except ImportError:
    from importlib.abc import Traversable

from ._github import fetch_github_directory_with_metadata
from ._metadata import is_valid_skill_name, _metadata_text, _metadata_provenance
from ._paths import normalize_bundle_path, resolve_path, skip_name
from .types import (
    BundleFile,
    BundledSkillMetadata,
    GitHubBundleOptions,
    KitupError,
    NormalizedSkillBundle,
    SkillFile,
    SkillInfo,
)


@dataclass(frozen=True)
class DirectoryBundle:
    path: str


@dataclass(frozen=True)
class FilesBundle:
    files: list[SkillFile]


@dataclass(frozen=True)
class GitHubBundle:
    options: GitHubBundleOptions


@dataclass(frozen=True)
class MetadataBundle:
    bundle: object
    metadata: BundledSkillMetadata


SkillBundle = DirectoryBundle | FilesBundle | GitHubBundle | MetadataBundle


def directory_bundle(path: str) -> DirectoryBundle:
    return DirectoryBundle(path=path)


def files_bundle(files: list[SkillFile]) -> FilesBundle:
    return FilesBundle(files=files)


def resources_bundle(root: Traversable) -> FilesBundle:
    files: list[SkillFile] = []
    _collect_resource_files(root, "", files)
    return files_bundle(files)


def github_bundle(options: GitHubBundleOptions) -> GitHubBundle:
    return GitHubBundle(options=options)


def with_bundle_metadata(
    bundle: SkillBundle, metadata: BundledSkillMetadata
) -> MetadataBundle:
    return MetadataBundle(bundle=bundle, metadata=metadata)


def _collect_resource_files(
    node: Traversable, prefix: str, files: list[SkillFile]
) -> None:
    children = sorted(node.iterdir(), key=lambda child: child.name)
    for child in children:
        name = child.name
        if skip_name(name):
            continue
        relative = f"{prefix}/{name}" if prefix else name
        if isinstance(child, Path) and child.is_symlink() and child.is_dir():
            continue
        if child.is_dir():
            _collect_resource_files(child, relative, files)
            continue
        if child.is_file():
            mode = child.stat().st_mode & 0o777 if isinstance(child, Path) else None
            files.append(
                SkillFile(path=relative, contents=child.read_bytes(), mode=mode)
            )


def validate_skill_bundle(bundle: SkillBundle, cwd: str | None = None) -> SkillInfo:
    try:
        normalized = normalize_skill_bundle(bundle, cwd=cwd)
    except Exception:
        return SkillInfo(valid=False, error_code="invalid-skill-bundle")

    return validate_normalized_skill_bundle(normalized)


def validate_normalized_skill_bundle(normalized: NormalizedSkillBundle) -> SkillInfo:
    skill_md = normalized.by_path.get("SKILL.md")
    if skill_md is None:
        return SkillInfo(valid=False, error_code="missing-skill-md")

    try:
        content = skill_md.bytes.decode("utf-8")
    except UnicodeDecodeError:
        return SkillInfo(valid=False, error_code="invalid-frontmatter")

    match = re.match(r"^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|\Z)", content)
    if match is None:
        return SkillInfo(valid=False, error_code="invalid-frontmatter")

    fields = _parse_frontmatter(match.group(1))
    skill_name = fields.get("name", "")
    description = fields.get("description", "")
    if (
        len(skill_name) > 64
        or not is_valid_skill_name(skill_name)
        or not description
        or len(description) > 1024
    ):
        return SkillInfo(valid=False, error_code="invalid-frontmatter")

    return SkillInfo(valid=True, skill_name=skill_name, description=description)


def compute_bundle_content_hash(bundle: SkillBundle, cwd: str | None = None) -> str:
    normalized = normalize_skill_bundle(bundle, cwd=cwd)
    return compute_normalized_bundle_content_hash(normalized)


def compute_normalized_bundle_content_hash(normalized: NormalizedSkillBundle) -> str:
    digest = hashlib.sha256()
    for file in normalized.files:
        digest.update(file.path.encode("utf-8"))
        digest.update(b"\0")
        digest.update(file.bytes)
        digest.update(b"\0")
    return f"sha256:{digest.hexdigest()}"


def normalize_skill_bundle(
    bundle: SkillBundle, cwd: str | None = None
) -> NormalizedSkillBundle:
    return _resolve_bundle_and_metadata(bundle, cwd=cwd)[0]


def normalize_directory_bundle(
    path: str, cwd: str | None = None
) -> NormalizedSkillBundle:
    root = resolve_path(path, cwd=cwd)
    if not root.is_dir():
        raise KitupError(f"invalid bundle directory: {root}")
    files: list[SkillFile] = []

    def fail(error: OSError) -> None:
        raise error

    for current_root, dirnames, filenames in os.walk(root, onerror=fail):
        dirnames[:] = sorted(name for name in dirnames if not skip_name(name))
        for filename in sorted(filenames):
            if skip_name(filename):
                continue
            source = Path(current_root) / filename
            relative = source.relative_to(root).as_posix()
            files.append(
                SkillFile(
                    path=relative,
                    contents=source.read_bytes(),
                    mode=source.stat().st_mode & 0o777,
                )
            )

    return normalize_files_bundle(files)


def normalize_files_bundle(files: list[SkillFile]) -> NormalizedSkillBundle:
    by_path: dict[str, BundleFile] = {}
    for file in files:
        normalized_path = normalize_bundle_path(file.path)
        if normalized_path is None:
            continue
        if normalized_path in by_path:
            raise KitupError(f"duplicate skill file: {normalized_path}")
        mode = (
            file.mode
            if file.mode is not None
            else _default_bundle_file_mode(normalized_path)
        )
        by_path[normalized_path] = BundleFile(
            path=normalized_path,
            bytes=file.contents.encode("utf-8")
            if isinstance(file.contents, str)
            else file.contents,
            mode=mode,
        )

    normalized_files = [by_path[path] for path in sorted(by_path)]
    return NormalizedSkillBundle(files=normalized_files, by_path=by_path)


def _default_bundle_file_mode(path: str) -> int:
    if path.startswith("scripts/"):
        return 0o755
    return 0o644


def copy_normalized_bundle(files: list[BundleFile], target_dir: str | Path) -> None:
    destination_root = Path(target_dir)
    destination_root.mkdir(parents=True, exist_ok=True)
    for file in files:
        destination = destination_root / file.path
        destination.parent.mkdir(parents=True, exist_ok=True)
        destination.write_bytes(file.bytes)
        destination.chmod(file.mode)


def _parse_frontmatter(content: str) -> dict[str, str]:
    try:
        root = yaml.compose(content, Loader=yaml.BaseLoader)
    except (yaml.YAMLError, RecursionError):
        return {}
    if not isinstance(root, yaml.MappingNode):
        return {}
    fields: dict[str, str] = {}
    seen = set()
    for key, value in root.value:
        if not isinstance(key, yaml.ScalarNode) or key.value in seen:
            return {}
        seen.add(key.value)
        if key.value not in ("name", "description"):
            continue
        if not isinstance(value, yaml.ScalarNode) or (
            value.style is None and value.value in ("~", "null", "Null", "NULL")
        ):
            return {}
        fields[key.value] = (
            value.value.strip() if key.value == "description" else value.value
        )
    return fields


def _resolve_bundle_and_metadata(
    skill_bundle: object, *, cwd: str | None
) -> tuple[NormalizedSkillBundle, dict[str, object]]:
    if isinstance(skill_bundle, MetadataBundle):
        normalized, metadata = _resolve_bundle_and_metadata(
            skill_bundle.bundle, cwd=cwd
        )
        supplied = skill_bundle.metadata
        provenance = {
            **(_metadata_provenance(metadata) or {}),
            **supplied.provenance,
        }
        metadata.update(
            {
                "source_id": supplied.source_id
                or _metadata_text(metadata, "source_id"),
                "cli_version": supplied.cli_version or None,
                "cli_revision": supplied.cli_revision or None,
                "provenance": provenance or None,
                "explicit": True,
            }
        )
        return normalized, metadata
    if isinstance(skill_bundle, DirectoryBundle):
        return normalize_directory_bundle(skill_bundle.path, cwd=cwd), {
            "source": "bundled"
        }
    if isinstance(skill_bundle, FilesBundle):
        return normalize_files_bundle(skill_bundle.files), {"source": "bundled"}
    if isinstance(skill_bundle, GitHubBundle):
        files, metadata = fetch_github_directory_with_metadata(skill_bundle.options)
        return normalize_files_bundle(files), metadata
    raise KitupError(f"unsupported bundle: {type(skill_bundle)!r}")


def _is_github_bundle(skill_bundle: object) -> bool:
    if isinstance(skill_bundle, GitHubBundle):
        return True
    if isinstance(skill_bundle, MetadataBundle):
        return _is_github_bundle(skill_bundle.bundle)
    return False
