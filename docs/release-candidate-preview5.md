# Preview 5 release preparation

Status: local preparation only, not a published release.

Target tag: `v0.1.0-preview.5`. First signed-update sequence: `1`.
The permanent Ed25519 public trust root is `release/update-public-key.txt`.
The private key is maintained separately; never copy it into Git, Actions,
containers, reports or release assets. An encrypted off-machine backup has been
created and recovery verified. Keep that backup current without disclosing the key.

## Required handoff

1. Review the exact source revision and pass the normal hosted PR checks. These
   protected changes must not go through the routine-code auto-merge path.
2. Build with `tools/package_release.py`, passing the public key above, sequence
   `1`, the target tag and a new external output directory. Run the packaged
   native app tests. Windows remains experimental until runtime testing passes.
3. Use `tools/update-sign` with the separately held private key, an explicit
   future expiry and the exact reviewed executable files. Verify the resulting
   `update-manifest.json` and all three files with `tools/package_smoke.py`.
4. The prepared tag-triggered release workflow validates the exact reviewed tag
   and sequence, uses the clean-source packager for all three binaries, and
   creates a **draft** release. This workflow change still requires normal review.
   Download those draft assets and sign those exact bytes locally; do not replace
   them with a different local build. Upload their signed manifest through the
   authorized maintainer process before publishing the draft. Never put the
   private signing key in the workflow. No tag or workflow is triggered by this
   preparation. The separate Docker job retains its existing image publication
   behavior; a tag is therefore a publication action and requires authorization.
5. Container builds accept public `UPDATE_PUBLIC_KEY` and `UPDATE_SEQUENCE`
   build arguments. Pass the same public key and sequence, and the release tag
   as `VERSION`. The app only reports updates; the user's Docker manager replaces
   the container. Do not mount the Docker socket.
6. Before making the release available, download its assets anonymously and
   verify their hashes and signature again. Verify discovery of the signed
   manifest, then update the supported preview image alias through the existing
   authorized publication process.

Earlier installs need one manual upgrade to acquire this trust root. Ed25519
update signatures are not Windows Authenticode signing and do not remove
SmartScreen warnings. Never claim all consoles or automatic diagnostics are
available in this candidate: those remain separate unfinished work.
