# Contributing

## Setup

Use the Go version in [go.mod](go.mod), the Node.js version in [.node-version](.node-version),
and the pnpm version in [package.json](package.json).
From the repository root:

```bash
pnpm install --frozen-lockfile
go build
```

Install the pnpm dependencies before building: `postinstall` builds the JavaScript and inspector assets that the Go binary embeds and uses Datamitsu's managed `uv` to install the Python type checker's dependencies.

## Testing

```bash
go test ./...
pnpm dm check
```

For CLI changes, see [the CLI test guide](test/cli/README.md) for running the golden tests and reviewing changes to expected output. To measure coverage, use `pnpm test:coverage:all`: it merges unit and CLI subprocess coverage into `coverage.out`.

For parser changes, use the Rust toolchain pinned in [parsers/rust-toolchain.toml](parsers/rust-toolchain.toml). The [parser fixture guide](internal/parsermanager/testdata/README.md) explains how to rebuild the fixture and parser catalog.

## Manual prerelease

After admission, `preview-tag` runs on `ubuntu-latest` in the dedicated `preview-tag` environment. It creates the generated tag with a repository-scoped GitHub App installation token from `PREVIEW_TAG_APP_ID` and `PREVIEW_TAG_PRIVATE_KEY`, then reads back the exact ref and commit. The job has no `GITHUB_TOKEN` permissions. A ruleset entry alone does not prove that the App can create the tag. A failed create or read blocks the registry publishers and GitHub Release. If the tag exists after a failure, keep it and inspect the original run; do not move or recreate it.

The GitHub Release publisher creates a draft through the REST API, validates the
creation response, and fetches that exact release by its returned ID before it
reads assets or uploads files. Retries locate an existing draft only after a
complete paginated release listing, then fetch and validate the selected ID.
Missing IDs, conflicting matches, failed verification, or changed identity stop the
publisher before asset writes. A create error or unverified response is not
retried within that invocation; inspect the draft state before retrying. The
publisher checks asset SHA-256 values and reads the same release ID after publish.

## Stable release checks

Before any publisher runs, admission checks the stable image aliases in GHCR and Docker Hub. Each existing alias must match the immutable tag for the version reported by the image. A mismatch stops the release. Verify both digests against the original release evidence before deciding which reference to repair. Promotion repeats the checks before moving any alias.

Admission rejects a stable VSIX above the 32 MiB verification download limit before any publisher runs. The editor publisher submits the prepared VSIX once. If submission is ambiguous or the version is not yet visible, it polls the store for up to 15 minutes. Only an exact SHA-256 match confirms publication. Do not retry the upload on a timeout.

For an existing setup-action tag without a GitHub Release, the action publisher checks the approved files, the remote tag and its ancestry on the destination's `main`. It does not move the tag. A release recovered for a historical tag is not marked Latest. This does not enable reruns of the product release workflow.

Stable and RC releases use PyPI trusted publishing. The publisher uploads only missing wheels and confirms all six SHA-256 digests against the prepared files before promotion. Manual prereleases and unstable builds do not publish to PyPI.

WinGet's `upstream` receipt means upstream `master` contains the exact version directory with only the three prepared manifests. For a new PR, the publisher pins fork `master` (F) and upstream `master` (U), requires F to be an ancestor of U, and requires the version directory to be absent from both. It builds one commit from F's tree with F as its sole parent, then verifies the commit identity and exact three-file tree delta before creating the release ref. Immediately before that ref, it rechecks F, the upstream fast-forward from U, and the target directory; it does not sync the fork. The PR targets upstream `master`; F is its merge base, so the three-dot diff contains only the three new manifests, not upstream-only workflow files. A PR URL is returned only after the open PR's exact branch, head SHA, upstream base, and returned PR ID are read back; it does not mean the version is available in the catalog. If PR creation is ambiguous, the publisher searches for that exact branch and never sends a second create request. If no matching PR can be verified, inspect the branch and PR state read-only; do not retry creation blindly.
An existing branch is verified from its own single parent, which must be an ancestor of current upstream; a later fork sync does not invalidate it. If that branch has no matching PR, the publisher fails closed rather than creating one.

## Recover a partial npm publication

Do not rerun a failed `unstable` release. Start a **new dispatch** on `main`. For each npm package, admission accepts the exact legacy cutover version or requires an older run of the same workflow. If tags differ, it checks the version and SHA-512 of each non-cutover package against that run's original build bundle. It does not publish missing archives from the old version or move their tags. Missing, expired or conflicting evidence blocks publication. `preview` still requires consistent tags.

The publisher confirms the entire nine-archive inventory before writing. It publishes the eight platform archives concurrently, each in its own pinned npm process and temporary working directory for a fresh trusted-publishing OIDC exchange. It waits for every platform publication and its exact-version bytes, downloadable tarball and channel reads to settle; any failure names the affected archive(s) and prevents wrapper publication. Only after all eight are confirmed does it publish the wrapper. After submission, the publisher retries **public reads**, never the upload. It waits up to one hour per package (five hours total across the publisher) for exact version metadata, a downloadable tarball matching the prepared bytes, and the intended channel. A timeout means _unconfirmed_, not _rejected_. A `404` in the checks below is not permission to resend an archive already submitted: wait for npm processing and CDN propagation, or obtain confirmation from npm that the submission was rejected. Do not repair a tag while propagation is pending.

The publisher invokes npm with `--json` and captures stdout for rejection
classification; npm stderr remains streamed. An `error.code` of `E422` plus a
first summary line confirming `422 Unprocessable Entity - PUT` to the exact
package at the selected registry is definitive. The publisher logs it
immediately, skips read-back for that package, waits for the other platform
workers to settle, and never publishes the wrapper. Other nonzero outcomes stay
ambiguous and use the existing read-only reconciliation without resubmitting.

Every package published for a new release must have public SLSA v1 provenance. When the resolved
product SHA matches the trusted workflow SHA, the pinned npm CLI generates provenance directly;
this keeps the same-SHA and tagged release paths on npm's native provenance. When a dispatch selects
a different product SHA, the protected publisher signs a bundle using the [canonical GitHub Actions
workflow/v1 build type](https://github.com/slsa-framework/github-actions-buildtypes/blob/main/workflow/v1/README.md).
Its external parameters contain only `workflow` and `inputs`; `inputs` records the raw `mode` and
`product_ref` from `github.event.inputs`. The product and control commits remain separate resolved
dependencies, each bound to its full ref and SHA. Unknown external or input fields are rejected.
The `internalParameters.github` object carries the numeric `repository_id` and `repository_owner_id` from the trusted GitHub context, matching npm CLI 12.2.3's native workflow provenance. Split dependencies place the control workflow source first and the selected product source second, as expected by the registry verifier.
The split verifier requires both IDs. Automatic same-SHA verification continues to accept previously valid native statements that predate these optional internal parameters.
Registry read-back verifies the signed subject, tarball SHA-512, source, workflow and run for all
nine packages before the wrapper is accepted. Previously published versions remain immutable and
are not republished to add provenance.

For a legacy version already published before this provenance requirement, use the following maintainer procedure only to reconcile that exact version. It cannot add provenance to an existing npm version and must not be used to create or backfill new releases. When the run logged different `previous` versions, use the entry for that package, not the wrapper's version.

1. Stop other writers, including queued releases, and keep them paused through verification. From the failed canonical `release.yml` run on `main`, record its ID, workflow SHA, attempt `1`, and the `previous`, `target` and `channel` logged by **Recheck npm channel order before publishing**. `previous: null` means the first `preview`. Confirm that `build` and `admit` succeeded. Use the artifact ID and SHA-256 from the original **Upload release bundle** step, not an artifact selected by name alone. Fix the cause of the failed upload before proceeding.
2. From a trusted release-control checkout, stage that bundle and inspect npm in read-only mode. Set `RUN_ID`, `WORKFLOW_SHA`, `ARTIFACT_ID`, `DIGEST` and `VERSION` from step 1 (`VERSION` is `target`). The checkout must have read access to GitHub Actions. Keep the extracted directory for reconciliation:

   ```bash
   export RUNNER_TEMP="$(mktemp -d)"
   GITHUB_REPOSITORY=datamitsu/datamitsu GITHUB_RUN_ID="$RUN_ID" GITHUB_RUN_ATTEMPT=1 GITHUB_SHA="$WORKFLOW_SHA" \
     pnpm dm runtime run uv-python314 -- -I .github/scripts/stage-release-payloads.py "$ARTIFACT_ID" "$DIGEST" "$VERSION"
   TARBALLS="$RUNNER_TEMP/release-payload/dist/npm"
   pnpm dm runtime run uv-python314 -- -I .github/scripts/check-npm-release.py "$TARBALLS" "$VERSION"
   ```

3. Before any write, check the selected channel on all nine packages with `npm view "$PKG" dist-tags --json --registry=https://registry.npmjs.org`. Inspect `@datamitsu/datamitsu` and its `-darwin`, `-freebsd`, `-linux` and `-win32` variants for `-arm64` and `-x64`. Each pointer must still equal the recorded `previous` or `target`. Stop on an unexpected or newer pointer, a digest mismatch, an unavailable bundle, or an uncertain registry response. Never infer the previous version from a majority vote.
4. With authorized **interactive npm maintainer credentials**, process the eight platform packages first, the wrapper last. For a `missing` archive, use `npm publish "$TARBALLS/$FILE" --access public --ignore-scripts --fetch-retries=0 --tag "$CHANNEL" --registry=https://registry.npmjs.org`, where `CHANNEL` is the recorded `preview` or `unstable`. Do not rebuild or unpublish. If an archive is `present`, its SHA-512 already matches: leave it alone if its tag is correct. Only if its tag still equals the recorded previous value (or confirmed initial absence), use `npm dist-tag add "$PKG@$VERSION" "$CHANNEL" --registry=https://registry.npmjs.org` as the maintainer. Re-read each pointer and exact version after writing; if a response is lost, repeat the read-only checks, not the write. Do not grant the CI publisher `Allow npm dist-tag`.
5. Before touching the wrapper, confirm all eight platform versions and tags; finally repeat the checks for all nine. Require `missing: []` and every selected channel equal to `target`. While the original artifact is still available (retention: 14 days), allow a **fresh dispatch** on `main`. For a manually completed npm job, admission verifies the original build bundle and all nine registry digests before applying the normal workflow ordering check. The original run remains failed; this procedure does not repair other destinations.

## Pull requests

Branch from `main`. Keep each pull request focused, describe the behavior change and list the checks you ran. Use signed Conventional Commits and leave the Git hooks enabled.
