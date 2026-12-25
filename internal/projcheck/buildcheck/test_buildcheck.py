#!/usr/bin/env python3
"""What a stranger might put into configure.py, and what an honest project puts there."""

import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import buildcheck  # noqa: E402

KNOWN = json.loads((Path(__file__).parent / "known.json").read_text(encoding="utf-8"))

# The shape of the public template, cut down to what the checks look at. Its statements are "known" here.
TEMPLATE = '''
import argparse
import sys
from pathlib import Path
from typing import Any, Dict, List
from tools.project import Object, ProgressCategory, ProjectConfig, calculate_progress, generate_build
parser = argparse.ArgumentParser()
args = parser.parse_args()
config = ProjectConfig()
config.version = str(args.version)
version_num = VERSIONS.index(config.version)
Matching = True
NonMatching = False
def MatchingFor(*versions):
    return config.version in versions
if args.mode == "configure":
    generate_build(config)
elif args.mode == "progress":
    calculate_progress(config)
'''
HEAD, LAST = TEMPLATE.split("if args.mode", 1)
STATEMENTS = [buildcheck.digest(buildcheck.canonical(node)) for node in buildcheck.ast.parse(TEMPLATE).body]


def run(settings: str, *, whole: str = "") -> dict:
    source = whole or HEAD + settings + "\nif args.mode" + LAST
    return buildcheck.check(source.encode(), {"statements": STATEMENTS})


HONEST = '''
VERSIONS = ["GAMEE1", "GAMEP1"]
config.dtk_tag = "v1.9.0"
config.linker_version = "GC/1.3.2"
cflags_base = ["-O4,p", '-pragma "cats off"', "-i include", f"-i build/{config.version}/include", f"-DV={version_num}"]
if args.debug:
    cflags_base.extend(["-sym on"])
if config.version == "GAMEP1":
    cflags_base += ["-DPAL=1"]
cflags_c = [f if f != "-O4,p" else "-O3,p" for f in cflags_base]
cflags_rel = [*cflags_base, "-sdata 0"] + ["-sdata2 0"]
def GameLib(name: str, objects: List[Object], flags=cflags_c) -> Dict[str, Any]:
    """One library."""
    return {"lib": name, "mw_version": config.linker_version, "cflags": flags, "src_dir": f"src/{name}", "objects": objects}
config.libs = [GameLib("game", [Object(MatchingFor("GAMEE1"), "game/a.cpp"), Object(NonMatching, "game/b.c", extra_cflags=["-g"])])]
config.progress_categories = [ProgressCategory("game", "Game Code")]
'''

HOSTILE = {
    "import": "import os",
    "import from the project": "from tools.evil import x",
    "call": '__import__("os").system("id")',
    "call in a value": 'x = [__import__("os").system("id")]',
    "call in a default": 'def f(a=print("x")):\n    return a',
    "call in a type note": 'def f(a: print("x")):\n    return a',
    "call in a return note": 'def f(a) -> print("x"):\n    return a',
    "call in a variable note": 'x: print("x") = 1',
    "decorator": "@print\ndef f():\n    return 1",
    "function with more": 'def f():\n    x = 1\n    return x',
    "class": "class A:\n    pass",
    "loop": "for x in [1]:\n    pass",
    "with": 'with open("x") as f:\n    pass',
    "replace a template name": "def generate_build(config):\n    return 1",
    "replace Object": "Object = 1",
    "replace args": "args = 1",
    "replace a builtin": "str = 1",
    "loop variable replaces a name": "x = [config for config in [1]]",
    "custom commands": 'config.custom_build_rules = [{"name": "x", "command": "id"}]',
    "own compiler": 'config.compilers_path = "tools"',
    "own dtk": 'config.dtk_path = "tools/dtk"',
    "own wrapper": 'config.wrapper = "tools/wrap"',
    "tag leads to another download": 'config.dtk_tag = "x/../../../../evil/repo/releases/download/v1"',
    "tag with a slash": 'config.dtk_tag = "a/b"',
    "tag computed": 'config.dtk_tag = f"{config.version}"',
    "linker from the project": 'config.linker_version = "GC/../../../tools/evil"',
    "compiler from the project": 'config.libs = [{"lib": "x", "mw_version": "../../tools/evil", "objects": []}]',
    "shell ;": 'config.ldflags = ["-g; id"]', "shell &": 'config.ldflags = ["-g & id"]', "shell |": 'config.ldflags = ["a | id"]',
    "shell $": 'config.ldflags = ["$(id)"]', "shell `": 'config.ldflags = ["`id`"]', "shell >": 'config.ldflags = ["a > b"]',
    "line break": 'config.ldflags = ["a\\nb"]', "windows variable": 'config.ldflags = ["%PATH%"]', "windows ^": 'config.ldflags = ["^"]',
    "response file": 'config.ldflags = ["@flags"]', "home": 'config.ldflags = ["~x"]', "drive": 'config.ldflags = ["C:/x"]',
    "backslash": 'config.ldflags = ["a\\\\b"]', "absolute": 'config.ldflags = ["-i /etc"]', "absolute object": 'x = [Object(True, "/etc/passwd")]',
    "outside": 'x = [Object(True, "../../x.c")]', "output": 'config.ldflags = ["-o x"]', "output 2": 'config.ldflags = ["-o", "x"]',
    "output 3": 'config.progress_report_args = ["--output=x"]', "plugin": 'config.asflags = ["-plugin x"]',
    "dots joined": 'x = "a." + "./b"', "dots in f-text": 'def f(a):\n    return f".{a}/x"\nx = f("./")', "text times": 'x = "." * 2',
    "f-text absolute": 'def f(a):\n    return f"{a}/etc"\nx = f("")', "f-text computed": 'x = f"{[1]}"', "f-text format": 'x = f"{version_num:>99}"',
    "join": 'x = "".join(["."])', "index": 'x = VERSIONS[0]', "lambda": "x = lambda: 1", "attribute": "x = config.__class__",
    "versions": 'VERSIONS = ["a b"]', "versions computed": "VERSIONS = [f\"{1}\"]", "delete": "del config", "try": "try:\n    pass\nfinally:\n    pass",
    "assert": "assert print(1)", "hidden in if": "if args.debug:\n    import os", "test calls": 'if print("x"):\n    pass',
    "walrus": "x = [(y := 1)]", "bytes": 'x = b"a"', "right-to-left text": 'x = "\u202e"',
}


class Test(unittest.TestCase):
    def test_honest_settings(self) -> None:
        self.assertEqual(run(HONEST)["problems"], [])

    def test_hostile_settings(self) -> None:
        for name, line in HOSTILE.items():
            with self.subTest(name):
                self.assertFalse(run(HONEST + line)["ok"], line)

    def test_whole_file(self) -> None:
        for name, source in {"empty": " ", "not python": "x = = 1", "another ending": HEAD + HONEST, "deep": "(" * 5000,
                             "nested": "x = " + "[" * 3000 + "]" * 3000, "zero byte": "x = 1\0"}.items():
            with self.subTest(name):
                self.assertFalse(run("", whole=source)["ok"])
        self.assertFalse(buildcheck.check(b"\xff\xfe", {"statements": STATEMENTS})["ok"])
        self.assertFalse(buildcheck.check(b"#" * (buildcheck.LIMIT + 1), {"statements": STATEMENTS})["ok"])

    def test_skeleton_ignores_settings_only(self) -> None:
        custom = HONEST + 'def own(x):\n    y = x\n    return y\nconfig.libs.append(own({"lib": "a", "objects": []}))\nmine = own([1])\n'
        base = run(custom)
        self.assertFalse(base["ok"])
        same = run(custom.replace('Object(NonMatching, "game/b.c"', 'Object(Matching, "game/b.c"').replace("-O4,p", "-O2"))
        self.assertEqual(base["skeleton"], same["skeleton"], "matching a file must not undo an approval")
        for old, new in (("y = x", "y = print(x)"), ("[1]", '[__import__("os")]'), ('"cflags": flags', '"cflags": []')):
            self.assertNotEqual(base["skeleton"], run(custom.replace(old, new))["skeleton"], new)
        self.assertNotEqual(base["skeleton"], run(custom + 'config.wrapper = "tools/x"\n')["skeleton"])

    def test_known_template(self) -> None:
        self.assertGreater(len(KNOWN["statements"]), 100)
        self.assertIn("tools/project.py", KNOWN["files"])


if __name__ == "__main__":
    unittest.main()
