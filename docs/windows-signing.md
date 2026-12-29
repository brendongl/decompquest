# Windows signing

**Current choice:** the plain `.exe` from GitHub is the only Windows download, and it may be unsigned at launch.
Nothing has been bought, registered or applied for.

## What an unsigned download means for a user

- Windows shows "Windows protected your PC" on the first open. The user has to choose **More info**, then
  **Run anyway**. Microsoft says this fades only after a file has been downloaded widely, and starts again with
  every new unsigned version.
- That is asked once. The installed copy, and every later self-update, does not carry the browser's "downloaded"
  mark, so it opens normally. The hosted Windows test checks this for the install and for an update.
- A PC with **Smart App Control** on may block an unsigned app outright, with no "Run anyway".
- A company or school PC may not offer "Run anyway".

A signed file still shows a warning at first, with the publisher's name instead of "unknown"; Microsoft no longer
gives any certificate a head start. The gain is that trust carries over from one version to the next.
See [Microsoft's page](https://learn.microsoft.com/windows/apps/package-and-deploy/smartscreen-reputation).

## Adding a signature to a release

The order matters, because the updater's own signature covers the final bytes:

1. `tools/package_release.py ... --out OUT` builds the files and adds the release details to each.
2. Sign a copy of `OUT/DecompQuest-windows-x64-experimental.exe` with the certificate, for example
   `signtool sign /fd SHA256 /tr <timestamp server> /td SHA256 ...`. Always use a timestamp, or the signature
   stops counting when the certificate expires.
3. `tools/package_release.py --out OUT --accept-signed-windows SIGNED.exe` checks that the signed copy is exactly
   the file from step 1 plus a signature, puts it in place, and updates `SHA256SUMS` and `provenance.json`. It
   refuses anything else, and refuses when an `update-manifest.json` from step 4 is already in the folder. It does not judge who signed: check that with
   `signtool verify /pa /v` on Windows.
4. `tools/update-sign` signs the final files for the updater (see [update-signing.md](update-signing.md)).

What is needed first: a code-signing certificate or signing service in the maintainer's name (an identity check, and
a key that lives in the provider's hardware or service, never in this repository), and an owner decision on where
step 2 runs. The release workflow makes draft files today, so steps 2 to 4 can be done by hand before publishing.

## Microsoft Store: decided against

For the record, a test package on a hosted machine installed, started from the Start menu, fetched its tools and
built the test game. An AI session failed there and was not looked into. Settings landed in the package's private
folder, which Windows deletes on uninstall.
