# Signed desktop updates: maintainer release procedure

## Trimmed release metadata

Go omits linker flags from build information with `-trimpath`. The reviewed
packager appends raw executable + UTF-8 JSON (1–4096 bytes) + four-byte big-endian
JSON length + exact 16-byte footer `DQRELEASEMETA01!` before signing. Fields:
`schema` (1), `rawSHA256`, `publicKey`, `sequence`, `version` (without leading v),
`os`, `arch`, `vcsRevision`.

The signer requires this trailer, checks raw executable digest, platform, clean
Go VCS metadata and revision, and requested key/sequence/version. Release builds
set `main.releaseMetadataRequired=true`; startup checks metadata against compiled
settings before helpers or app startup. Development builds may omit a trailer,
but validate it when present. The signature covers the entire final binary.

This proves packaging consistency, **not independent source provenance**. The
reviewed build and signing process remains trusted; metadata alone cannot prove
that binary instructions implement reviewed source or contain the declared linker
values. The real app checks those values at startup; a mismatched build can still
be signed but will refuse to start. Test the packaged native binary before signing
and retain platform runtime testing as a separate release gate. The signer verifies
and hashes one bounded byte snapshot, so a concurrent path replacement cannot
change which bytes the signature describes.

The updater is **fail-closed until a public trust key is compiled into a release**.
Adding an update button does not provision signing or prove Windows replacement.
The prepared release workflow injects the reviewed public key and sequence and
stages desktop files in a draft release. It does not hold the private key or
produce signed manifests. Sign the exact draft downloads locally before the
authorized maintainer publishes them. This document does not authorize publishing.

## Trust boundary

- A maintainer must provision and securely back up an Ed25519 signing key outside
  the checkout. Do not place it in Git, workflow output, build flags, app settings,
  a container image, or an uploaded artifact.
- The signer accepts one unencrypted Ed25519 PKCS#8 PEM key file, with no
  group/other permissions (0600 on Unix). Run signing on a trusted Linux or macOS
  machine; the tool refuses Windows signing until Windows key ACL checks exist.
- Only the **public** key is embedded in binaries, base64-encoded raw 32-byte
  Ed25519 public-key bytes. Never use the PEM text or private-key bytes as a build
  flag. Keep the same trust root for ordinary upgrades; key rotation needs its own
  reviewed migration. Losing the private key requires a manually trusted new app.
- Choose an increasing positive integer sequence for each release. The signed
  manifest and every binary must contain the same sequence. Version strings are
  for people; rollback protection uses this sequence.
- The release version must match the binary version, except the tag's leading
  `v`. A reused version/tag must never be repointed to different executables.

## Build and review first

`tools/package_release.py` builds Linux x64/arm64 and the experimental Windows
GUI executable from an exact clean Git snapshot. Supply the release version,
sequence, public key and a new output directory outside the checkout:

```text
python3 tools/package_release.py --version v1.0.0-preview.1 --sequence 1 \
  --public-key PUBLIC_BASE64_KEY --out /EXTERNAL/OUTPUT/new-release
```

Dependencies must already be cached. The helper does not sign, upload, provision
keys or download dependencies. Its provenance and SHA256SUMS files describe the
actual output bytes and commit; they are not a substitute for a signed manifest.

Use a clean, reviewed source revision and the normal test/release process. In
addition to normal release flags, compile these values:

```text
-X main.updatePublicKey=PUBLIC_BASE64_KEY
-X main.updateSequence=RELEASE_SEQUENCE
-X main.version=VERSION_WITHOUT_LEADING_V
```

Never put a private key in `-ldflags`. Build raw platform executables, not ZIP
files: the updater installs the verified executable directly. Assets must be
at most 128 MiB. Keep the reviewed binaries unchanged between signing and upload.

Inspect the first updater-enabled Windows build on Windows before treating its
replacement/restart/rollback path as supported. Cross-compilation is not a
runtime test. Test an invalid signature, damaged binary, cancelled download,
failed new startup and normal upgrade with retained settings.

## Sign locally

From the repository root, substitute the maintainer-owned external key path,
the exact release tag, sequence, explicit UTC expiry and reviewed binary paths:

```text
go run ./tools/update-sign \
  --key /EXTERNAL/PRIVATE/LOCATION/release-key.pem \
  --repo-root . \
  --version v1.0.0-preview.1 \
  --sequence 1 \
  --expires 2027-01-01T00:00:00Z \
  --asset linux/amd64=dist/DecompQuest-linux-x64 \
  --asset linux/arm64=dist/DecompQuest-linux-arm64 \
  --asset windows/amd64=dist/DecompQuest-windows-x64-experimental.exe \
  --out dist/update-manifest.json
```

The date above is an example, not an automatically renewed policy. Choose a
future expiry deliberately; an expired manifest is rejected and cannot update
users until a fresh signed manifest is released. The tool refuses overwriting an
existing output, keys inside the repository, symlink assets, invalid platforms,
dirty-build metadata, and trailers lacking the expected public key, sequence or
version. It hashes the actual bytes and checks Go build metadata. This is not a
replacement for source review or tests.

Output is deterministic for identical binaries, version, sequence, expiry and
key, regardless of `--asset` ordering. It is JSON with base64 `payload` and
`signature`; the Ed25519 signature covers the exact decoded payload bytes. Do not
reformat the decoded payload or edit a hash after signing.

## Publish only through the authorized release process

The signer never uploads anything. The authorized release process must publish
the unchanged binaries and `update-manifest.json` on the exact signed tag under
`brendongl/decompquest`. The updater only accepts those official GitHub release
URLs and trusted GitHub asset redirects; arbitrary URLs are rejected.

The app discovers manifests from a bounded page of the official repository's
GitHub releases. Preview builds consider prereleases; stable builds consider
stable releases. Drafts, mismatched tags and foreign asset URLs are rejected.
The highest independently signed sequence wins, not the order of an unsigned
release list. Verify discovery against the published channel before enabling
updates for users; a missing signing key or manifest still means no update.

Preserve the signing key separately from GitHub credentials. A compromised
release-upload token must not also reveal the independent signing key.

## Installation and recovery

The desktop app requires the shift to be paused and waits for registered work
and imports to finish. It stages and hashes the download, starts a copy of the
existing app as a helper, and exits only after that helper starts. The helper
waits for the old process to exit, independently verifies the envelope and binary,
saves the previous executable, then replaces and starts the new executable.
A private nonce and exact version confirm startup; a failed startup is stopped
and the previous executable is restored and restarted.

Before starting the helper, the app exclusively creates a bounded journal beside
its executable. The journal includes the signed release envelope and an
informational original hash; **the unsigned original hash never authorizes
restoring or executing a backup**. No new secret is created and the LAN control
credential is not reused.

On the next ordinary startup, recovery validates the signature, exact running
version/sequence/platform and current executable checksum. Only a running binary
that matches the signed new release may finalize the transaction: any regular
leftover backup and journal are moved into a freshly created private sibling
recovery directory, not deleted or executed. Destinations are app-generated, not
read from journal paths. Symlinks, malformed records and mismatched executables
are refused. Active helper startup defers cleanup until its handshake completes.

If the original or an unknown executable is running, recovery preserves the
files and explains that manual recovery is needed. **If the executable is absent
or cannot launch, startup recovery cannot run.** Keep the backup safe and reinstall
an official verified download; do not claim that a power failure automatically
rolls back. File sync and atomic replacement reduce interruption risks, but
filesystem/Windows power-loss durability and antivirus interference still need
dedicated runtime testing. Recovery artifacts are local files, not release assets.
Docker is notification-only: update it with its Docker manager, without giving
the app a Docker socket.

## Local verification

```text
go test ./tools/update-sign
go test -race ./tools/update-sign
go test ./app -run TestUpdate
```

Tests generate ephemeral keys and synthetic executables in isolated temporary
directories. They never read a production signing key or publish a release.
