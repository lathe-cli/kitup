---
name: kitup-agent-sync
description: Compare agent support in kitup with releases of npx skills and gh skill (gh skills). Use for upstream agent changes, detection, or directory compatibility.
---

# Compare agent support

Keep the review read-only. Limit it to the six questions below. Skip unrelated CLI and skill features.

## Find the release changes

Use the last completed comparison as the baseline. If none is available, start with these releases.

| Upstream | Baseline | Source files |
| --- | --- | --- |
| [vercel-labs/skills](https://github.com/vercel-labs/skills) | [v1.11.0](https://github.com/vercel-labs/skills/tree/5a6667828c196eb777dd1dc55189464b6f08a333) | `src/agents/definitions.ts`, `src/agents/detect.ts`, `src/agents/installer.ts` |
| [cli/cli](https://github.com/cli/cli) | [v2.108.0](https://github.com/cli/cli/tree/2f28d66fec4786d7e0fe6e549407932b73435b81) | `internal/skills/registry/registry.go`, `pkg/cmd/skills/install/install.go` |

Find the latest published versions. Use the npm commit and resolve the GitHub CLI tag to a commit.

```sh
npm view skills@latest version gitHead --json
gh api repos/cli/cli/releases/latest --jq .tag_name
```

Compare each baseline with its release commit. Follow changes into helpers and tests that affect agent behavior.
Compare the results with `spec/hosts.json` and `docs/host-adapter-contract.md` on the current kitup main branch.

## Review the agents

| Area | Question |
| --- | --- |
| Additions | Which upstream agents still lack a kitup target after you match IDs and aliases? |
| Renames | Do both names resolve to the same canonical ID? Confirm the rename before you propose an alias. |
| Automatic detection | Which host markers cause missed or false matches? Separate installed hosts from the calling agent and explicit choices. |
| Install paths | Which project and user directories take priority? Do agents that share a directory write only one copy? |
| Environment variables | Does a custom root change detection, the destination, or both? Compare the default and overridden paths. |
| Legacy directories | If both directories exist, can kitup update and remove the old managed copy without creating a duplicate? |

Use host documentation to resolve conflicting paths. For uncertain behavior, use a temporary home and project with isolated configuration paths.
Shared directories alone cannot establish that an agent is installed.

Report the versions and only the differences that affect kitup. Give each affected agent, the user impact, a recommendation, and a source link pinned to a commit.
Flag missing evidence. If the comparison is complete and nothing changed, say so in one line.
