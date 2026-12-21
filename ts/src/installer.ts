import { lstat } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import type {
  Host,
  InstallWriteError,
  InstallOptions,
  InstallReport,
  UninstallOptions,
  UninstallReport,
  StatusOptions,
  StatusReport,
  TargetGroup,
  TargetResult,
  TargetError,
  UpdateReason,
} from "./types.js";
import {
  resolveSkillBundle,
  validateNormalizedSkill,
  contentHash,
  isGitHubBundle,
  type NormalizedSkillBundle,
  type ResolvedBundleMetadata,
} from "./bundle.js";
import { resolveInstallTargetsForLifecycle } from "./hosts.js";
import {
  modeDiffers,
  readMetadata,
  writeManagedSkill,
  ownershipConflict,
  removeManagedSkill,
  entryReason,
  repairSkillBundle,
  installedMetadata,
  installedMetadataEqual,
  writeMetadata,
} from "./storage.js";

export function isInstallWriteError(
  error: unknown,
): error is InstallWriteError {
  if (!(error instanceof Error) || !("report" in error)) return false;
  const report = error.report as InstallReport | undefined;
  return (
    Array.isArray(report?.errors) &&
    report.errors.some((e) => e?.reason === "write-failed")
  );
}

export async function installBundledSkill(
  options: InstallOptions,
): Promise<InstallReport> {
  return runInstall(await prepareInstall(options), true);
}

export async function planBundledSkill(
  options: InstallOptions,
): Promise<InstallReport> {
  return runInstall(await prepareInstall(options), false);
}

export async function prepareInstall(options: InstallOptions, hosts?: Host[]) {
  if (!options.appId) return emptyInstallReport([{ reason: "invalid-app-id" }]);
  if (options.installedOnly && options.force)
    return emptyInstallReport([{ reason: "installed-only-force" }]);

  const cwd = options.cwd ?? process.cwd();
  let bundle: NormalizedSkillBundle;
  let bundleMetadata: ResolvedBundleMetadata;
  try {
    ({ bundle, metadata: bundleMetadata } = await resolveSkillBundle(
      options.skillBundle,
      cwd,
    ));
  } catch {
    return emptyInstallReport([
      {
        reason: isGitHubBundle(options.skillBundle)
          ? "bundle-resolve-failed"
          : "invalid-skill-bundle",
      },
    ]);
  }
  const skill = validateNormalizedSkill(bundle);
  if (!skill.valid || !skill.skillName) {
    return emptyInstallReport([{ reason: skill.errorCode }]);
  }

  const hash = contentHash(bundle);
  const refreshRoots = new Map<string, string>();
  const { targets, errors } = await resolveInstallTargetsForLifecycle(
    { ...options, skillName: skill.skillName },
    options.appId,
    refreshRoots,
    hosts,
    Boolean(options.installedOnly),
  );
  const expectedMetadata = installedMetadata(
    options.appId,
    skill.skillName,
    hash,
    bundleMetadata,
  );
  return {
    bundle,
    refreshRoots,
    targets,
    errors,
    expectedMetadata,
    githubSource: bundleMetadata.githubSource,
    explicit: bundleMetadata.explicit,
    force: options.force,
    installedOnly: Boolean(options.installedOnly),
  };
}

async function directDirectories(base: string, dir: string) {
  for (; dir !== base; dir = dirname(dir)) {
    if (dir === dirname(dir)) return false;
    try {
      if (!(await lstat(dir)).isDirectory()) return false;
    } catch (error: any) {
      if (error.code !== "ENOENT") return false;
    }
  }
  return true;
}

async function isDirectCopy(
  base: string,
  target: string,
  bundle?: NormalizedSkillBundle,
) {
  try {
    const info = await lstat(join(target, ".kitup.json"));
    if (!info.isFile() || (bundle && info.nlink !== 1)) return false;
  } catch {
    return false;
  }
  const root = resolve(target);
  if (!(await directDirectories(resolve(base), root))) return false;
  for (const file of bundle ?? []) {
    const path = join(root, file.path);
    if (!(await directDirectories(root, dirname(path)))) return false;
    try {
      const info = await lstat(path);
      if (
        info.isFile() &&
        modeDiffers(info.mode, file.mode) &&
        info.nlink !== 1
      )
        return false;
    } catch (error: any) {
      if (error.code !== "ENOENT") return false;
    }
  }
  return true;
}

export async function runInstall(
  prepared: Awaited<ReturnType<typeof prepareInstall>>,
  write: boolean,
): Promise<InstallReport> {
  if ("installed" in prepared) return prepared;
  const {
    bundle,
    targets,
    errors,
    expectedMetadata,
    explicit,
    force,
    installedOnly,
  } = prepared;
  const report = emptyInstallReport([...errors]);
  for (const target of targets) {
    const result = targetResult(target);
    const { exists, value } = await readMetadata(target.targetDir);
    const base = prepared.refreshRoots.get(target.targetDir);
    const sameHash = value?.hash === expectedMetadata.hash;
    if (
      base !== undefined &&
      !(await isDirectCopy(
        base,
        target.targetDir,
        sameHash ? bundle : undefined,
      ))
    ) {
      report.conflicts.push({ ...result, reason: "unmanaged" });
      continue;
    }
    if (installedOnly && !exists) {
      report.skipped.push({ ...result, reason: "missing" });
      continue;
    }
    const conflict = exists
      ? ownershipConflict(
          value,
          expectedMetadata.appId,
          expectedMetadata.skillName,
        )
      : undefined;
    if (conflict && (installedOnly || base !== undefined || !force)) {
      report.conflicts.push({ ...result, reason: conflict });
      continue;
    }
    if (exists && !conflict) {
      const entry = await entryReason(target.targetDir);
      if (
        entry === "unmanaged" ||
        (entry === "missing" && base === undefined)
      ) {
        report.conflicts.push({ ...result, reason: "unmanaged" });
        continue;
      }
    }
    let updateReason: UpdateReason = "content-changed";
    try {
      if (exists && !conflict && sameHash) {
        const repaired = await repairSkillBundle(
          bundle,
          target.targetDir,
          write,
          base !== undefined,
        );
        const metadataChanged =
          explicit && !installedMetadataEqual(value!, expectedMetadata);
        if (!repaired && !metadataChanged) {
          report.skipped.push({ ...result, reason: "unchanged" });
          continue;
        }
        updateReason = repaired ? "repair" : "metadata-changed";
        if (write) await writeMetadata(target.targetDir, expectedMetadata);
      } else if (write) {
        await writeManagedSkill(
          bundle,
          target.targetDir,
          expectedMetadata,
          exists,
        );
      }
    } catch (error) {
      if (!write || !(error instanceof Error)) throw error;
      report.errors.push({
        reason: "write-failed",
        value: target.targetDir,
        skillName: target.skillName,
        ...("hostId" in result ? { hostId: result.hostId } : {}),
      });
      throw Object.assign(error, { report });
    }
    if (exists) report.updated.push({ ...result, reason: updateReason });
    else report.installed.push(result);
  }

  return report;
}

export async function updateBundledSkill(
  options: InstallOptions,
): Promise<InstallReport> {
  return installBundledSkill(options);
}

export async function uninstallBundledSkill(
  options: UninstallOptions,
): Promise<UninstallReport> {
  const report: UninstallReport = {
    removed: [],
    skipped: [],
    conflicts: [],
    errors: [],
  };
  for await (const { target, metadata } of ownedTargets(options, report)) {
    if (!metadata) {
      report.skipped.push({ ...target, reason: "missing" });
      continue;
    }
    const reason = await removeManagedSkill(
      target.targetDir,
      options.appId,
      options.skillName,
    );
    if (reason) report.conflicts.push({ ...target, reason });
    else report.removed.push(target);
  }
  return report;
}

export async function statusBundledSkill(
  options: StatusOptions,
): Promise<StatusReport> {
  const report: StatusReport = {
    installed: [],
    missing: [],
    conflicts: [],
    errors: [],
  };
  for await (const { target, metadata } of ownedTargets(options, report)) {
    const reason = metadata && (await entryReason(target.targetDir));
    if (!metadata || reason === "missing") report.missing.push(target);
    else if (reason) report.conflicts.push({ ...target, reason });
    else report.installed.push({ ...target, metadata });
  }
  return report;
}

async function* ownedTargets(
  options: UninstallOptions,
  report: Pick<StatusReport, "conflicts" | "errors">,
) {
  if (!options.appId) {
    report.errors.push({ reason: "invalid-app-id" });
    return;
  }
  const { targets, errors } = await resolveInstallTargetsForLifecycle(
    options,
    options.appId,
  );
  report.errors.push(...errors);
  for (const group of targets) {
    const target = targetResult(group);
    const { exists, value } = await readMetadata(target.targetDir);
    const reason = exists
      ? ownershipConflict(value, options.appId, options.skillName)
      : undefined;
    if (reason) report.conflicts.push({ ...target, reason });
    else yield { target, metadata: value };
  }
}

function targetResult(target: TargetGroup): TargetResult {
  const base = { skillName: target.skillName, targetDir: target.targetDir };
  return target.hostIds.length === 1
    ? { hostId: target.hostIds[0], ...base }
    : { hostIds: target.hostIds, ...base };
}

export function emptyInstallReport(errors: TargetError[] = []): InstallReport {
  return { installed: [], updated: [], skipped: [], conflicts: [], errors };
}
