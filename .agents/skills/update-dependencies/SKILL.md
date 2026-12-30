---
name: update-dependencies
description: Refresh or audit dependencies in the Datamitsu core repository. Use for requests to update dependencies, bring everything up to date, check for stale versions, or refresh any dependency ecosystem. A request without an ecosystem includes every registry row; open Dependabot PRs are inputs, not the inventory. Do not use for release publication or dependency walkthroughs.
---

# Update Datamitsu dependencies

1. Read [the dependency registry](references/registry.md) in full. Follow the repository rules linked there before touching their surfaces. For audit-only requests, stop before writes.
2. Record the branch, base and existing changes. Preserve the user's edits and staging. Inventory tracked files using the registry discovery commands; add a row for each new dependency source. On a broad request, check every row, including explicitly fixed references. On a scoped request, still follow linked pins and regenerated outputs.
3. Resolve the latest eligible release from an authoritative source. Check the project's age, compatibility, channel and integrity policies. Compare Dependabot proposals with the current tree. Prefer the latest compatible release when a newer one is blocked. Check release notes for changes that affect this repository. Do not bypass minimum release age, digest verification, lockfiles, parser fixture checks or compatibility gates. Do not conflate a project's support floor with its CI toolchain.
4. Change the authorities and mirrors together, then regenerate locks and derived files with the documented commands. Inspect lock, asset and platform changes. Do not stage, publish, dispatch release jobs or run managed-config reconciliation without separate authorization.
5. Verify the affected consumers using the final pins. Record each row as **updated**, **current**, **held** (policy or compatibility), or **blocked** (missing evidence or failed verification). Include changed pins, evidence for held/blocked entries, and the checks that ran. A dependency you did not check is not current.
