# Host Adapter Contract

`spec/hosts.json` is the shared host adapter database for every kitup SDK implementation.

Each host entry describes where a local Agent Skill can be installed and how the SDK can decide whether that host is likely present on the machine.

## Path Order

`projectSkillsDirs` and `userSkillsDirs` are ordered.

The first path is the canonical install target for that host. Later paths are compatible discovery roots that the host also scans. For each selected host, install and update refresh every copy that matches the app ID and skill name. The preview lists the same targets.

If no copy matches, the SDK selects the first kitup-managed copy of the same skill and checks ownership before writing. If no managed copy exists, it uses the first existing directory or the canonical path when none exist. Regular files do not count as compatible install directories.

Project paths must be relative paths. User paths must be home-relative paths beginning with `~/`.
All adapter paths use `/` separators and non-empty segments; `.`, `..`, backslashes, colons, and NUL bytes are invalid.

If multiple selected hosts resolve to the same target directory, SDKs must copy once and associate that installed target with every matching host. Shared roots such as `.agents/skills` are common and should not produce duplicate writes.

Uninstall removes every valid kitup-owned copy for the requested `appId` and skill across the selected hosts' configured paths. This cleans up duplicate owned copies left by earlier target selection while preserving unmanaged and other-owner directories.

## Aliases

`aliases` are accepted input names for one host adapter.

Canonical ids use lowercase kebab-case. Aliases may also contain dots when preserving an external ecosystem identifier.

Aliases are for ecosystem compatibility only. SDK result objects should return the canonical `id`, not the alias, unless the caller needs an echo of the original selector.

## Detection

`detect` is only a default selector for `agents: "auto"`.

Detection checks path existence across every `detect` entry: a host is detected when any of its non-generic entries exists. Entries may be home-relative paths such as `~/.codex` or project-relative paths such as `.replit`.

`detect` may be empty when no host-specific path-only evidence exists. Such hosts remain available through explicit selection. Do not add generic placeholder paths to make the array non-empty.

Every `detect` entry must be evidence that this specific host is present:

- Generic shared roots (`~/.agents`, `~/.agents/skills`, `~/.config/agents`, `.agents`, `.agents/skills`, `package.json`) never count as evidence and are ignored by detection.
- An entry must not be one of the host's own install directories — a kitup install would create that directory itself and turn into next run's false detection evidence.
- An entry must not point at another host's namespace; a host that scans other tools' skill directories expresses that through `projectSkillsDirs`/`userSkillsDirs` compatibility paths, not through `detect`. Hosts that share their entire install surface (one product namespace) may share detection evidence.

SDK host-spec loaders reject non-generic detection paths that duplicate the same host's install directories, including in custom `hostsFile` overrides. `scripts/check.mjs` also enforces cross-host ownership for the canonical adapter table.

Detection must not run host binaries, start editors, mutate configuration, or require network access.

Explicit host selection should still resolve install targets even when detection paths are absent.

For example, `rovo` detects [Rovo CLI](https://community.atlassian.com/forums/discussion/3315222/introducing-rovo-cli-beta) by `~/.rovo/config.yml`. An explicit install can create `~/.rovo/skills` on its own, so that directory alone does not trigger automatic selection. The older Rovo Dev CLI keeps its separate `rovodev` host.

## Status

- `verified`: confirmed against current official documentation and local product behavior or local filesystem state.
- `documented`: sourced from current official documentation, but not locally exercised.
- `community`: contributed path mapping that still needs host-specific confirmation.
- `experimental`: likely path or early product behavior that needs confirmation before broad claims.

Do not mark a host `verified` only because another host scans its compatibility path.

## Adapter Additions

To add a host:

1. Add or update the host in `spec/hosts.json`.
2. Include at least one project or user skill directory.
3. Put native or recommended paths before compatibility paths.
4. Add or update golden cases when behavior changes.
5. Keep installer behavior data-driven; do not add host-specific branching unless the generic path resolver cannot express the host.

## Verification

After changing `spec/hosts.json`, regenerate host constants and run the parity gate:

```bash
make generate
make check
```

Use `make generate-check` in CI or review workflows to verify generated host constants are current.
