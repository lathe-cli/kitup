# Installed-Only Refresh and Drift Checks

Use `installedOnly` (`--installed-only`) with `planBundledSkill` / `--dry-run` for offline drift checks against the current binary's bundle, and with `installBundledSkill` to refresh existing kitup-owned copies without installing into other hosts.

```bash
mycli skill install --installed-only --dry-run --json
mycli skill install --installed-only --yes
```

## Semantics

- Drift compares `.kitup.json` records (content hash, explicit build metadata, and entry repair) rather than hashing arbitrary user-edited files on disk.
- `auto` or `*` scans all hosts that support the requested scope and selects only existing kitup-owned copies. Hosts without paths for that scope and unowned directories are skipped.
- Explicit `--agent` targets still report `unsupported-scope`, `skipped` (`missing`), or `conflicts` without creating new installs.
- Workflows skip scope and agent selection prompts (falling back to `defaultScope` or `user`) and return an empty report when no owned copies exist.
- Write-time checks re-verify ownership so a directory removed or replaced before write is never created or overwritten.
- Combining `installedOnly` with `force` is rejected with `installed-only-force` in both flag parsing and core install.

## Update Reasons

Each entry in `InstallReport.updated` includes a `reason` field:

- `content-changed`: bundle hash changed or a forced overwrite replaced the target.
- `repair`: `SKILL.md` was restored or file permissions were repaired while the bundle hash matched.
- `metadata-changed`: bundle bytes matched and no repair was needed, but explicit `BundledSkillMetadata` differed.
