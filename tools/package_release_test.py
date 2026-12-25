"""Unit tests only; never compile, sign, publish or access live configuration."""
import base64
import hashlib
import importlib.util
import json
import struct
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("package_release", Path(__file__).with_name("package_release.py"))
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)
KEY = base64.b64encode(bytes(range(32))).decode()


class ReleasePackagingTests(unittest.TestCase):
    def test_validation(self):
        release.validate("v1.2.3-preview.6", 7, KEY)
        for version in ("1.2.3", "v1.2.3;evil", "v1.2.3\n", "v1.2"):
            with self.assertRaises(ValueError):
                release.validate(version, 7, KEY)
        for sequence in (0, -1, 2**64, True):
            with self.assertRaises(ValueError):
                release.validate("v1.2.3", sequence, KEY)
        for key in ("not-base64", base64.b64encode(b"short").decode(), KEY + "\n"):
            with self.assertRaises(ValueError):
                release.validate("v1.2.3", 1, key)

    def test_commands(self):
        for goos, arch, filename in release.PLATFORMS:
            command, env = release.build_command("v1.2.3", 9, KEY, goos, arch, Path(filename))
            self.assertIn("-trimpath", command)
            self.assertIn("-buildvcs=true", command)
            flags = command[command.index("-ldflags") + 1]
            self.assertIn("main.version=1.2.3", flags)
            self.assertIn("main.updateSequence=9", flags)
            self.assertIn("main.updatePublicKey=" + KEY, flags)
            self.assertIn("main.previewBuild=true", flags)
            self.assertIn("main.handInBuild=true", flags)
            self.assertIn("main.releaseMetadataRequired=true", flags)
            self.assertEqual("-H=windowsgui" in flags, goos == "windows")
            self.assertEqual((env["GOOS"], env["GOARCH"], env["CGO_ENABLED"]), (goos, arch, "0"))
            self.assertEqual(env["GOPROXY"], "off")

    def test_github_client_id(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "id.txt"
            self.assertEqual(release.github_client_id(path), "")
            path.write_text("Ov23liAbCdEfGhIjKlMn\n")
            self.assertEqual(release.github_client_id(path), "Ov23liAbCdEfGhIjKlMn")
            path.write_text("x -X main.version=9")
            with self.assertRaises(ValueError):
                release.github_client_id(path)

    def test_docker_stays_local(self):
        dockerfile = (Path(__file__).resolve().parents[1] / "Dockerfile").read_text(encoding="utf-8")
        self.assertNotIn("handInBuild", dockerfile)

    def test_output_must_be_new_and_outside_checkout(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp).resolve()
            repo = root / "repo"
            repo.mkdir()
            for output in (repo, repo / "dist", root):
                with self.assertRaises(ValueError):
                    release.output_path(repo, output)
            self.assertEqual(release.output_path(repo, root / "new"), root / "new")

    def test_dirty_source_refused(self):
        with tempfile.TemporaryDirectory() as temp:
            repo = Path(temp)
            with patch.object(release, "git", side_effect=[str(repo), "?? untracked"]):
                with self.assertRaisesRegex(ValueError, "untracked"):
                    release.clean_head(repo)
            with patch.object(release, "git", side_effect=[str(repo), " M app/main.go"]):
                with self.assertRaisesRegex(ValueError, "tracked"):
                    release.clean_head(repo)

    def test_provenance_has_public_fields_and_content_hashes(self):
        head = "a" * 40
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            repo = root / "repo"
            repo.mkdir()
            output = root / "release"
            def run(command, **kwargs):
                self.assertFalse(kwargs.get("shell", False))
                if command[:2] == ["git", "clone"]:
                    Path(command[-1]).mkdir()
                if command[:2] == ["go", "build"]:
                    Path(command[command.index("-o") + 1]).write_bytes(b"synthetic executable")
            def inspect(command, **kwargs):
                if command[:3] == ["go", "version", "-m"]:
                    return f"build vcs.revision={head}\nbuild vcs.modified=false\n"
                return "go version fixture linux/amd64\n"
            with patch.object(release, "clean_head", return_value=head), patch.object(release.subprocess, "run", side_effect=run), patch.object(release.subprocess, "check_output", side_effect=inspect):
                result = release.package(repo, output, "v1.2.3", 9, KEY)
            manifest = json.loads((output / "provenance.json").read_text())
            self.assertEqual(manifest, result)
            self.assertEqual(manifest["commit"], head)
            self.assertFalse(manifest["signed"])
            self.assertFalse(manifest["published"])
            self.assertEqual(len(manifest["assets"]), 3)
            self.assertNotIn(str(root), json.dumps(manifest))
            for asset in manifest["assets"]:
                payload = (output / asset['name']).read_bytes()
                self.assertEqual(asset['sha256'], hashlib.sha256(payload).hexdigest())
                self.assertTrue(payload.endswith(release.METADATA_FOOTER))
                end = len(payload) - len(release.METADATA_FOOTER) - 4
                size = struct.unpack('>I', payload[end:end+4])[0]
                metadata = json.loads(payload[end-size:end])
                if asset['os'] == 'windows':
                    self.assertEqual(len(payload) % 8, 0, "Windows signing must not need to add padding")
                self.assertEqual(metadata['rawSHA256'], hashlib.sha256(b'synthetic executable').hexdigest())
                self.assertEqual(metadata['vcsRevision'], head)
                self.assertEqual(metadata['sequence'], 9)
                self.assertEqual(metadata['publicKey'], KEY)
                self.assertEqual(metadata['os'], asset['os'])
                with self.assertRaisesRegex(ValueError, 'already contains'):
                    release.append_metadata(output / asset['name'], 'v1.2.3', 9, KEY, asset['os'], asset['arch'], head)
            self.assertEqual(len((output / "SHA256SUMS").read_text().splitlines()), 3)

    def test_windows_signature_is_accepted_only_around_the_built_file(self):
        def program(body):
            head = bytearray(1024)
            head[:2] = b"MZ"
            struct.pack_into("<I", head, 60, 128)
            head[128:132] = b"PE\0\0"
            struct.pack_into("<H", head, 152, 0x20B)
            return bytes(head) + body

        def sign(data, certificate=b"C" * 16):
            signed = bytearray(data)
            checksum, pointer = release.pe_signature_fields(data)
            struct.pack_into("<I", signed, checksum, 0x1234)
            struct.pack_into("<II", signed, pointer, len(data), len(certificate))
            return bytes(signed) + certificate

        with tempfile.TemporaryDirectory() as temp:
            out = Path(temp)
            built, other = program(b"built..."), program(b"changed.")
            (out / "app.exe").write_bytes(built)
            record = release.artifact_record(out / "app.exe", "windows", "amd64")
            (out / "provenance.json").write_text(json.dumps({"assets": [record]}))
            signed = out / "signed.exe"
            for bad in (built, sign(other), sign(built) + b"hidden"):
                signed.write_bytes(bad)
                with self.assertRaises(ValueError):
                    release.accept_signed_windows(out, signed)
                self.assertEqual((out / "app.exe").read_bytes(), built)
            signed.write_bytes(sign(built))
            result = release.accept_signed_windows(out, signed)["assets"][0]
            final = (out / "app.exe").read_bytes()
            self.assertEqual(final, sign(built))
            self.assertEqual(result["sha256"], hashlib.sha256(final).hexdigest())
            self.assertEqual(result["unsignedSHA256"], record["sha256"])
            self.assertIn(result["sha256"], (out / "SHA256SUMS").read_text())
            (out / "update-manifest.json").write_text("{}")
            with self.assertRaisesRegex(ValueError, "already signed"):
                release.accept_signed_windows(out, signed)


if __name__ == "__main__":
    unittest.main()
