---
title: GitHub Releases
description: Download datamitsu binaries, deb/rpm/apk packages, and verification files directly from GitHub Releases
---

# GitHub Releases

Every stable release on the
[releases page](https://github.com/datamitsu/datamitsu/releases) ships:

- **Archives** — `datamitsu_<version>_<os>_<arch>.tar.gz` (Linux, macOS, FreeBSD) and
  `.zip` (Windows) for `amd64` and `arm64`
- **Linux packages** — `.deb`, `.rpm`, and `.apk`
- **`checksums.txt`** — SHA-256 of every asset, plus
  `checksums.txt.sigstore.json`, its keyless
  [cosign](https://docs.sigstore.dev/) signature
- **SBOMs** — one per archive
- **`datamitsu_parsers_<version>.wasm`** — the parser module, downloaded by the
  CLI on demand and verified against the SHA-256 the config pins (the value
  `checksums.txt` records). This asset is one of two channels: the same module
  is also published as an OCI artifact at
  `ghcr.io/datamitsu/datamitsu-parsers`, which a config can pin instead — see
  [Output Parsers](../../reference/configuration-api.md#output-parsers-parsers)
- **`datamitsu-<version>.vsix`** — the [VS Code extension](./vscode.md) for
  manual installs

Release candidates on GitHub include their own VSIX for manual installation.
The editor stores publish stable builds only. A release candidate uses the
same base extension version as its corresponding stable build.

## Verify the release manifest

Obtain the SHA-256 values for the checksum manifest and its Sigstore bundle from
an independently authenticated release announcement or mirror manifest. If
either value is unavailable, stop: do not download or process that artifact.
Verify both files before asking Cosign to authenticate the manifest:

```bash
VERSION=0.2.1
CHECKSUMS_SHA256="<trusted-sha256-for-checksums.txt>"
SIGSTORE_BUNDLE_SHA256="<trusted-sha256-for-checksums.txt.sigstore.json>"
curl --fail --location --remote-name \
  "https://github.com/datamitsu/datamitsu/releases/download/v${VERSION}/checksums.txt"
curl --fail --location --remote-name \
  "https://github.com/datamitsu/datamitsu/releases/download/v${VERSION}/checksums.txt.sigstore.json"
printf '%s  %s\n' "$CHECKSUMS_SHA256" checksums.txt | sha256sum --check -
printf '%s  %s\n' "$SIGSTORE_BUNDLE_SHA256" checksums.txt.sigstore.json | sha256sum --check -
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp 'https://github.com/datamitsu/datamitsu/.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
```

## Binary archive

Select the asset and extract its expected SHA-256 from the authenticated
manifest **before** downloading it. Verify the bytes before extraction:

```bash
ASSET="datamitsu_${VERSION}_linux_amd64.tar.gz"
EXPECTED_SHA256=$(awk -v asset="$ASSET" '$2 == asset { print $1 }' checksums.txt)
test "${#EXPECTED_SHA256}" -eq 64

curl --fail --location --remote-name \
  "https://github.com/datamitsu/datamitsu/releases/download/v${VERSION}/${ASSET}"
printf '%s  %s\n' "$EXPECTED_SHA256" "$ASSET" | sha256sum --check -
tar -xzf "$ASSET"
sudo install -m 0755 datamitsu /usr/local/bin/datamitsu
```

## Linux packages

Download the selected package only after obtaining its SHA-256 from the verified
manifest above, and run the same `sha256sum --check -` step before installing it:

```bash
# Debian / Ubuntu
sudo dpkg -i datamitsu_${VERSION}_linux_amd64.deb

# Fedora / RHEL
sudo rpm -i datamitsu_${VERSION}_linux_amd64.rpm

# Alpine
sudo apk add --allow-untrusted datamitsu_${VERSION}_linux_amd64.apk
```

## Manual prereleases

In Actions, select **Release**, use the workflow from `main`, and choose a mode.
Use `product_ref` to build an unmerged branch in `verify` or `unstable` mode.
The selected branch supplies the product source. The workflow supplies the
wheel packaging hook and parser manifest generator, including for older branches.
For `verify`, preview or unstable, use a fresh **Run workflow**, not **Re-run jobs**.
For a failed tag release, keep the tag and original bundle and inspect what was published.
Tagged releases and manual prereleases wait up to 20 minutes for the matching `main` push CI to finish.
`verify` checks artifacts without publishing. An approved `prerelease` publishes
a GitHub Pre-release, not Latest, with the checked archives, signed checksums,
parser module, and its `parsers-oci.json` pin. The signed `checksums.txt` lists
only the files attached to this preview. VSIX packages are built for stable and
RC tags, not manual runs. `unstable` does not create a
GitHub tag or Release. Check the Summary in the same **Release** run;
a successful preparation alone does not confirm publication.
For stable releases, the Summary links the WinGet pull request while it awaits review.
Submission is not availability in the WinGet catalog.

## Verify provenance

On stable and RC tag pushes, the eight platform archives (`.tar.gz` or `.zip`) carry
[GitHub build provenance attestations](https://docs.github.com/en/actions/security-for-github-actions/using-artifact-attestations):

```bash
gh attestation verify "datamitsu_${VERSION}_linux_amd64.tar.gz" --repo datamitsu/datamitsu \
  --signer-workflow datamitsu/datamitsu/.github/workflows/release.yml --source-ref "refs/tags/v${VERSION}"
```

See [Supply Chain Security](../../guides/supply-chain-security.md) for the full
verification model.
