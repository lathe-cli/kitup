# Install errors

## Before installation

The YAML frontmatter in `SKILL.md` must contain a top-level `name` and `description`. Both fields accept quoted text and block scalars. The SDK rejects duplicate names, empty descriptions, and null values. The name must contain 1 to 64 lowercase ASCII letters, digits, or hyphens. Hyphens must separate groups of letters or digits. The description must contain 1 to 1,024 Unicode code points after trimming. You can still inspect and uninstall older copies with longer names.

If GitHub does not confirm a complete directory tree, the SDK returns `bundle-resolve-failed`. If the SDK cannot read a local directory, it returns `invalid-skill-bundle`. Both errors stop installation before any target changes.

## Partial writes

If an install or update write fails, kitup stops at that target. Earlier writes remain in place. The partial report lists completed targets and identifies the failed directory in `errors[].value` with reason `write-failed`. For workflow calls, `workflow.plan` retains the full plan and `workflow.report` contains the partial report.

- TypeScript preserves the original error. Use `isInstallWriteError(error)` to access `error.report` and the optional `error.workflow`.
- Go returns the report and the error together. See [Go](API.md#go) for JSON output.
- Python preserves the original `OSError`. Use `getattr(error, "report", None)` and `getattr(error, "workflow", None)` to read the available results.
- Rust returns an `io::Error` with the original error kind. Use `error.get_ref().and_then(|e| e.downcast_ref::<kitup::InstallWriteError>())` to access `report`, `workflow`, and the original `source` error. Read the OS error code from `source.raw_os_error()`.
