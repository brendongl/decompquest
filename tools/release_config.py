"""Validate public release inputs; never reads a private key or publishes."""
import argparse
import json
from pathlib import Path

from package_release import validate


def release_config(root, tag, ref_type, repository):
    if ref_type != "tag" or repository != "brendongl/decompquest":
        raise ValueError("release preparation requires an official repository tag, not a branch or fork")
    config = json.loads((root / "release/candidate.json").read_text())
    key = (root / "release/update-public-key.txt").read_text().strip()
    validate(config["version"], config["sequence"], key)
    if tag != config["version"]:
        raise ValueError("tag differs from the reviewed release candidate; do not reuse a sequence for another release")
    return dict(version=tag, sequence=config["sequence"], public_key=key)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--ref-type", required=True)
    parser.add_argument("--repository", required=True)
    parser.add_argument("--github-output", type=Path)
    args = parser.parse_args()
    result = release_config(Path(__file__).resolve().parents[1], args.tag, args.ref_type, args.repository)
    if args.github_output:
        with args.github_output.open("a") as output:
            for key, value in result.items():
                output.write(f"{key}={value}\n")
    else:
        print(json.dumps(result))


if __name__ == "__main__":
    main()
