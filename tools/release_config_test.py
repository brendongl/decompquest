import json
from pathlib import Path
import tempfile
import unittest

from release_config import release_config


class ReleaseConfigTests(unittest.TestCase):
    def test_public_config_and_ref_binding(self):
        with tempfile.TemporaryDirectory() as scratch:
            root = Path(scratch)
            (root / "release").mkdir()
            (root / "release/candidate.json").write_text(json.dumps({"version": "v1.0.0-preview.1", "sequence": 1}))
            (root / "release/update-public-key.txt").write_text("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n")
            result = release_config(root, "v1.0.0-preview.1", "tag", "brendongl/decompquest")
            self.assertEqual(result["sequence"], 1)
            for tag, kind, repo in [("main", "branch", "brendongl/decompquest"), ("v1.0.0-preview.2", "tag", "brendongl/decompquest"), ("v1.0.0-preview.1", "tag", "someone/fork")]:
                with self.assertRaises(ValueError):
                    release_config(root, tag, kind, repo)
            (root / "release/update-public-key.txt").write_text("invalid")
            with self.assertRaises(ValueError):
                release_config(root, "v1.0.0-preview.1", "tag", "brendongl/decompquest")


if __name__ == "__main__":
    unittest.main()
