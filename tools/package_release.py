#!/usr/bin/env python3
"""Build unsigned, OTA-keyed release binaries from one clean Git commit.

No signing, key generation, uploads, dependency downloads or publication.
Use tools/update-sign separately with a reviewed external private key.
"""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import struct
import subprocess
import tempfile

PLATFORMS = (("linux", "amd64", "DecompQuest-linux-x64"),
             ("linux", "arm64", "DecompQuest-linux-arm64"),
             ("windows", "amd64", "DecompQuest-windows-x64-experimental.exe"))
VERSION = re.compile(r"v[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?\Z")
METADATA_FOOTER = b"DQRELEASEMETA01!"


def validate(version, sequence, public_key):
    if not VERSION.fullmatch(version):
        raise ValueError("version must be an exact v-prefixed release tag")
    if not isinstance(sequence, int) or isinstance(sequence, bool) or not 0 < sequence < 2**64:
        raise ValueError("sequence must be a positive uint64")
    try:
        key = base64.b64decode(public_key, validate=True)
    except (ValueError, TypeError) as exc:
        raise ValueError("public key must be base64-encoded raw Ed25519 public bytes") from exc
    if len(key) != 32 or base64.b64encode(key).decode() != public_key:
        raise ValueError("public key must contain exactly 32 bytes in canonical base64")


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args], text=True).strip()


def clean_head(repo):
    if Path(git(repo, "rev-parse", "--show-toplevel")).resolve() != repo.resolve():
        raise ValueError("repo must be the exact Git checkout root")
    if git(repo, "status", "--porcelain=v1", "--untracked-files=all"):
        raise ValueError("source checkout has tracked or untracked changes; commit reviewed work first")
    head = git(repo, "rev-parse", "HEAD")
    if not re.fullmatch(r"[0-9a-f]{40}|[0-9a-f]{64}", head):
        raise ValueError("source HEAD is not a full commit hash")
    return head


def output_path(repo, output):
    output = Path(output).expanduser().resolve()
    if output == repo.resolve() or repo.resolve() in output.parents:
        raise ValueError("output directory must be outside the checkout")
    if output.exists():
        raise ValueError("output directory must be new; refusing overwrite")
    if not output.parent.is_dir():
        raise ValueError("output parent directory must already exist")
    return output


def github_client_id(path=Path(__file__).resolve().parents[1] / "release/github-client-id.txt"):
    """Public ID of the GitHub sign-in app. Without the file, the app keeps work local and says why."""
    if not path.exists():
        return ""
    value = path.read_text(encoding="ascii").strip()
    if not re.fullmatch(r"[A-Za-z0-9.]{10,40}", value):
        raise ValueError("release/github-client-id.txt must hold one GitHub client ID")
    return value


def build_command(version, sequence, public_key, goos, arch, output):
    validate(version, sequence, public_key)
    if (goos, arch) not in {(p[0], p[1]) for p in PLATFORMS}:
        raise ValueError("unsupported release target")
    flags = ["-s", "-w"]
    if goos == "windows":
        flags.append("-H=windowsgui")
    for value in (f"main.version={version[1:]}", "main.previewBuild=true",
                  # The one switch that lets the app send work at all. Docker and plain builds leave it off.
                  "main.handInBuild=true", f"main.githubClientID={github_client_id()}",
                  "main.registryURL=https://raw.githubusercontent.com/brendongl/decompquest/main/registry/projects.json",
                  "main.projectHome=https://github.com/brendongl/decompquest",
                  "main.serviceURL=https://api.decompquest.com",
                  f"main.updatePublicKey={public_key}", f"main.updateSequence={sequence}",
                  "main.releaseMetadataRequired=true"):
        flags.extend(("-X", value))
    command = ["go", "build", "-mod=readonly", "-buildvcs=true", "-trimpath", "-ldflags", " ".join(flags), "-o", str(output), "./app"]
    environment = {"GOOS": goos, "GOARCH": arch, "CGO_ENABLED": "0", "GOTOOLCHAIN": "local",
                   "GOPROXY": "off", "GOSUMDB": "off", "GOFLAGS": "", "GOWORK": "off"}
    return command, environment


def artifact_record(path, goos, arch):
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(block)
    return {"name": path.name, "os": goos, "arch": arch,
            "sha256": digest.hexdigest(), "size": path.stat().st_size}


def pe_signature_fields(data):
    """Offsets of the two header fields Windows signing fills in: checksum and signature pointer."""
    pe = struct.unpack_from("<I", data, 60)[0] if len(data) >= 64 and data[:2] == b"MZ" else 0
    if not pe or data[pe:pe + 4] != b"PE\0\0":
        raise ValueError("not a Windows program")
    optional = pe + 24
    directories = optional + (112 if struct.unpack_from("<H", data, optional)[0] == 0x20B else 96)
    return optional + 64, directories + 4 * 8


def without_authenticode(data):
    """The program as it was before Windows signing. Must agree with internal/releasemeta."""
    checksum, pointer = pe_signature_fields(data)
    offset, size = struct.unpack_from("<II", data, pointer)
    if not size or offset % 8 or offset + size != len(data):
        raise ValueError("the file has no Windows signature at its end")
    raw = bytearray(data[:offset])
    raw[checksum:checksum + 4] = bytes(4)
    raw[pointer:pointer + 8] = bytes(8)
    return bytes(raw)


def accept_signed_windows(release, signed):
    """Swap in the Authenticode-signed Windows file. Run BEFORE tools/update-sign, which signs final bytes."""
    release = Path(release)
    if (release / "update-manifest.json").exists():
        raise ValueError("the update manifest is already signed; Windows signing must come first")
    provenance = json.loads((release / "provenance.json").read_text())
    index, asset = next((i, a) for i, a in enumerate(provenance["assets"]) if a["os"] == "windows")
    target, data = release / asset["name"], Path(signed).read_bytes()
    if without_authenticode(data) != target.read_bytes():
        raise ValueError("the signed file is not the one built here plus a Windows signature")
    fresh = target.with_suffix(".signed")
    fresh.write_bytes(data)
    os.replace(fresh, target)
    provenance["assets"][index] = artifact_record(target, asset["os"], asset["arch"]) | {
        "authenticode": True, "unsignedSHA256": asset["sha256"]}
    (release / "provenance.json").write_text(json.dumps(provenance, indent=2) + "\n")
    (release / "SHA256SUMS").write_text("".join(f"{a['sha256']}  {a['name']}\n" for a in provenance["assets"]))
    return provenance


def append_metadata(path, version, sequence, public_key, goos, arch, head):
    """Consistency record, not independent provenance; signatures cover it too."""
    record = artifact_record(path, goos, arch)
    with path.open("rb") as source:
        source.seek(max(0, record["size"] - len(METADATA_FOOTER)))
        if source.read() == METADATA_FOOTER:
            raise ValueError("executable already contains release metadata")
    metadata = {"schema": 1, "rawSHA256": record["sha256"], "publicKey": public_key,
                "sequence": sequence, "version": version[1:], "os": goos, "arch": arch,
                "vcsRevision": head}
    encoded = json.dumps(metadata, separators=(",", ":"), sort_keys=True).encode("utf-8")
    if goos == "windows":
        # Windows signing starts its signature on an 8-byte boundary and pads up to it. Do the padding
        # here (spaces are valid JSON) so that the trailer still ends exactly where the signature starts.
        encoded += b" " * (-(record["size"] + len(encoded) + 4 + len(METADATA_FOOTER)) % 8)
    if not 0 < len(encoded) <= 4096:
        raise ValueError("release metadata exceeds its bounded size")
    with path.open("ab") as output:
        output.write(encoded + struct.pack(">I", len(encoded)) + METADATA_FOOTER)
        output.flush()
        os.fsync(output.fileno())


def package(repo, output, version, sequence, public_key):
    validate(version, sequence, public_key)
    repo = Path(repo).resolve()
    head = clean_head(repo)
    output = output_path(repo, output)
    # Snapshot one exact commit; ignored/local files cannot enter the build.
    # Keep failed output for diagnosis, never silently delete or overwrite it.
    output.mkdir(mode=0o700)
    artifacts = []
    with tempfile.TemporaryDirectory(prefix="decompquest-release-source-") as scratch:
        source = Path(scratch) / "source"
        subprocess.run(["git", "clone", "--quiet", "--no-hardlinks", "--no-checkout", "--", str(repo), str(source)], check=True)
        subprocess.run(["git", "-C", str(source), "checkout", "--quiet", "--detach", head], check=True)
        if clean_head(source) != head:
            raise ValueError("snapshot HEAD differs from reviewed source")
        for goos, arch, name in PLATFORMS:
            path = output / name
            command, changes = build_command(version, sequence, public_key, goos, arch, path)
            subprocess.run(command, cwd=source, env=dict(os.environ, **changes), check=True)
            info = subprocess.check_output(["go", "version", "-m", str(path)], text=True)
            if f"vcs.revision={head}" not in info or "vcs.modified=false" not in info:
                raise ValueError("compiled binary lacks exact clean-source provenance")
            append_metadata(path, version, sequence, public_key, goos, arch, head)
            artifacts.append(artifact_record(path, goos, arch))
        if clean_head(source) != head:
            raise ValueError("build modified its source snapshot")
    provenance = {"source": "https://github.com/brendongl/decompquest", "commit": head,
                  "version": version, "sequence": sequence, "publicKey": public_key,
                  "preview": True, "signed": False, "published": False,
                  "goVersion": subprocess.check_output(["go", "version"], text=True).strip(), "assets": artifacts}
    with (output / "provenance.json").open("x") as file:
        json.dump(provenance, file, indent=2)
        file.write("\n")
    with (output / "SHA256SUMS").open("x") as file:
        for asset in artifacts:
            file.write(f"{asset['sha256']}  {asset['name']}\n")
    return provenance


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", type=Path, default=Path(__file__).resolve().parents[1])
    parser.add_argument("--version")
    parser.add_argument("--sequence", type=int)
    parser.add_argument("--public-key", help="base64 raw32 Ed25519 PUBLIC key; never private key")
    parser.add_argument("--out", required=True, type=Path, help="new output directory outside checkout")
    parser.add_argument("--accept-signed-windows", type=Path, metavar="EXE",
                        help="second step: replace the Windows file in --out with this Authenticode-signed copy")
    args = parser.parse_args()
    if not args.accept_signed_windows and None in (args.version, args.sequence, args.public_key):
        parser.error("--version, --sequence and --public-key are required")
    try:
        if args.accept_signed_windows:
            accept_signed_windows(args.out, args.accept_signed_windows)
            print("Windows signature accepted. Now run tools/update-sign on these files. Nothing uploaded.")
            return
        result = package(args.repo, args.out, args.version, args.sequence, args.public_key)
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        parser.exit(1, f"Packaging stopped: {exc}\n")
    print(f"Built {len(result['assets'])} unsigned preview binaries from {result['commit']}. Nothing uploaded.")


if __name__ == "__main__":
    main()
