#!/usr/bin/env python3
"""Is a project's configure.py the public decomp-toolkit template plus plain settings? Never runs the file.

configure.py is a Python program that every contributor's computer runs. Projects must change it: the list of game
files, compiler flags and versions live in it. So it can never be identical to the template. This check reads it as
a syntax tree and accepts a statement only if it is

  1. exactly a statement of a published template version, or
  2. a setting: a name or an allowed config entry set to plain values, or a one-line helper that returns them.

Plain values cannot read files, start programs or call anything but the template's own Object() and
ProgressCategory(). Every text in them is limited to characters that mean nothing to a command line, and may not
point outside the project, because the template puts these texts into build commands.

Prints JSON: {"ok": bool, "problems": [...], "skeleton": "<sha256 of everything that is not a setting>"}
"skeleton" lets a person's approval of a customised file survive ordinary changes to its settings.

  python3 -I buildcheck.py < configure.py
  python3 -I buildcheck.py --learn /path/to/dtk-template > known.json     (maintainers: after a template release)
"""

from __future__ import annotations

import ast
import builtins
import hashlib
import json
import re
import subprocess
import sys
from pathlib import Path

LIMIT = 2 << 20
SCRIPTS = ("tools/__init__.py", "tools/changes_fmt.py", "tools/decompctx.py", "tools/download_tool.py",
           "tools/ninja_syntax.py", "tools/project.py", "tools/transform_dep.py")
TAG = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,39}")
COMPILER = re.compile(r"(?:GC|Wii)/[0-9][A-Za-z0-9.]{0,19}")
VERSION = re.compile(r"[A-Za-z0-9][A-Za-z0-9_-]{0,39}")
TEXT = re.compile(r"[A-Za-z0-9 _./,+=\"'*\[\]-]*")
TAGS = {"binutils_tag", "compilers_tag", "dtk_tag", "objdiff_tag", "sjiswrap_tag", "wibo_tag"}
SETTINGS = TAGS | {
    "asflags", "ldflags", "libs", "linker_version", "progress_all", "progress_categories", "progress_code_fancy_frac",
    "progress_code_fancy_item", "progress_data_fancy_frac", "progress_data_fancy_item", "progress_each_module",
    "progress_modules", "progress_report_args", "progress_use_fancy", "print_progress_categories", "rel_empty_file",
    "rel_strip_partial", "scratch_preset_id", "shift_jis", "warn_missing_config", "warn_missing_source",
}
READABLE = {"config": {"version", "linker_version", "non_matching"},
            "args": {"debug", "map", "non_matching", "progress", "verbose", "warn"}}
ANNOTATIONS = {"Any", "Dict", "List", "Object", "Optional", "Set", "Tuple", "Union", "bool", "dict", "int", "list", "str"}
FIXED = {"Object", "ProgressCategory", "ProjectConfig", "Path", "args", "argparse", "calculate_progress", "config",
         "generate_build", "is_windows", "parser", "sys", "__file__", "__name__", "__builtins__", "__loader__", "__spec__",
         *ANNOTATIONS, *dir(builtins)}


class No(Exception):
    pass


def canonical(node: object) -> object:
    """The same for every Python version, unlike ast.dump()."""
    if isinstance(node, ast.AST):
        fields = {name: canonical(value) for name, value in ast.iter_fields(node)
                  if name not in ("ctx", "kind", "type_comment", "type_params") and value not in (None, [])}
        if isinstance(node, ast.Constant):
            fields = {"value": repr(node.value)}
        return [type(node).__name__, fields]
    if isinstance(node, list):
        return [canonical(item) for item in node]
    return repr(node)


def digest(value: object) -> str:
    return hashlib.sha256(json.dumps(value, sort_keys=True).encode()).hexdigest()


def text_ok(text: str) -> None:
    """Rules that also hold when two texts are joined: nothing ends in "." or a space, so no ".." can be built."""
    if not TEXT.fullmatch(text):
        bad = next(c for c in text if not TEXT.fullmatch(c))
        raise No(f"a setting contains the character {ascii(bad)}")
    if ".." in text or text.endswith("."):
        raise No("a setting points outside the project folder")
    if re.search(r"(^|[\s\"'=,])/", text) or text != text.strip():
        raise No("a setting holds an absolute path or stray spaces")
    if re.search(r"(^|[\s\"'])(-o|--output|-plugin\S*|--plugin\S*|-wrapper|-B\S*|-fplugin\S*|-specs\S*)($|[\s\"'=])", text):
        raise No("a setting redirects the output or loads a plugin")


class Checker:
    def __init__(self, known: set[str], trusting: bool = False) -> None:
        self.known = known
        self.trusting = trusting  # only for the skeleton: helpers that are part of it may be called
        self.lists: set[str] = set()
        self.names: set[str] = {"version_num"}
        self.versions: set[str] = {"version_num"}
        self.calls: set[str] = {"Object", "ProgressCategory"}

    # ---------- values ----------

    def pure(self, node: ast.AST, local: frozenset[str] = frozenset()) -> bool:
        """Refuses anything but plain values. True when the value is certainly a list."""
        go = lambda child: self.pure(child, local)
        if isinstance(node, ast.Constant):
            if isinstance(node.value, str):
                text_ok(node.value)
            elif not (node.value is None or isinstance(node.value, (bool, int, float))):
                raise No("a setting has an unusual value")
            return False
        if isinstance(node, ast.Name):
            if node.id not in local and node.id not in self.names:
                raise No(f"a setting uses {node.id[:40]!a}, which is not a plain value")
            return node.id in self.lists and node.id not in local
        if isinstance(node, ast.Attribute):
            if isinstance(node.value, ast.Name) and node.attr in READABLE.get(node.value.id, ()):
                return False
            raise No("a setting reads something other than plain values")
        if isinstance(node, (ast.List, ast.Tuple, ast.Set)):
            for item in node.elts:
                go(item)
            return isinstance(node, ast.List)
        if isinstance(node, ast.Dict):
            for key, value in zip(node.keys, node.values):
                if key is not None:
                    go(key)
                go(value)
            return False
        if isinstance(node, ast.Starred):
            go(node.value)
            return False
        if isinstance(node, ast.JoinedStr):
            self.joined(node, local)
            return False
        if isinstance(node, ast.BinOp) and isinstance(node.op, ast.Add):
            left, right = go(node.left), go(node.right)
            if left or right:  # joining texts with + could build what text_ok() refuses
                return True
            raise No("a setting is computed")
        if isinstance(node, ast.IfExp):
            go(node.test)
            left, right = go(node.body), go(node.orelse)
            return left and right
        if isinstance(node, ast.BoolOp):
            for value in node.values:
                go(value)
            return False
        if isinstance(node, ast.UnaryOp) and isinstance(node.op, (ast.Not, ast.USub)):
            go(node.operand)
            return False
        if isinstance(node, ast.Compare):
            for value in (node.left, *node.comparators):
                go(value)
            return False
        if isinstance(node, (ast.ListComp, ast.GeneratorExp)):  # [flag for flag in cflags if flag != "-g"]
            inner = local
            for loop in node.generators:
                if loop.is_async or not isinstance(loop.target, ast.Name) or loop.target.id in FIXED:
                    raise No("a setting is computed")
                self.pure(loop.iter, inner)
                inner = inner | {loop.target.id}
                for test in loop.ifs:
                    self.pure(test, inner)
            self.pure(node.elt, inner)
            return isinstance(node, ast.ListComp)
        if isinstance(node, ast.Call):
            if isinstance(node.func, ast.Name) and node.func.id == "list" and len(node.args) == 1 and not node.keywords:
                go(node.args[0])
                return True
            if not isinstance(node.func, ast.Name) or node.func.id not in self.calls or node.func.id in local:
                raise No("a setting calls a function")
            for value in (*node.args, *(keyword.value for keyword in node.keywords)):
                go(value)
            return False
        raise No("a setting is computed")

    def joined(self, node: ast.JoinedStr, local: frozenset[str]) -> None:
        """f"-DVERSION_{config.version}" and the like."""
        before = "text"
        for part in node.values:
            if isinstance(part, ast.Constant):
                text = str(part.value)
                if not TEXT.fullmatch(text) or ".." in text or text.endswith("."):
                    raise No("a setting contains a character or path that is not allowed")
                rest = text[1:] if text.startswith("/") and before == "version" else text
                if re.search(r"(^|[\s\"'=,])/", rest):
                    raise No("a setting holds an absolute path")
                if re.search(r"(^|[\s\"'])-o\s*$", text) or re.search(r"--output|plugin", text):
                    raise No("a setting redirects the output or loads a plugin")
                before = "text"
                continue
            value = part.value
            if part.conversion != -1 or part.format_spec is not None:
                raise No("a setting is computed")
            self.pure(value, local)
            fixed = (isinstance(value, ast.Attribute) and value.attr in ("version", "linker_version")) or (
                isinstance(value, ast.Name) and value.id in self.versions and value.id not in local)
            if not (fixed or isinstance(value, ast.Name)):
                raise No("a setting is computed")
            before = "version" if fixed else "name"

    def annotation(self, node: ast.AST | None) -> None:
        for part in ast.walk(node) if node else ():
            if isinstance(part, ast.Name) and part.id in ANNOTATIONS:
                continue
            if isinstance(part, ast.Constant) and part.value is None:
                continue
            if not isinstance(part, (ast.Subscript, ast.Tuple, ast.List, ast.Load, ast.Index)):
                raise No("a helper function has an unusual type note")

    # ---------- statements ----------

    def assign(self, target: ast.AST, value: ast.AST) -> None:
        if isinstance(target, ast.Name):
            if target.id in FIXED or target.id.startswith("__"):
                raise No(f"it replaces {target.id[:40]!a}")
            if target.id == "VERSIONS" and not (isinstance(value, ast.List) and all(
                    isinstance(item, ast.Constant) and isinstance(item.value, str) and VERSION.fullmatch(item.value)
                    for item in value.elts)):
                raise No("the list of game versions is not a plain list")
            is_list = self.pure(value)
            self.calls.discard(target.id)
            self.names.add(target.id)
            self.versions.discard(target.id)
            (self.lists.add if is_list else self.lists.discard)(target.id)
            return
        if isinstance(target, ast.Attribute) and isinstance(target.value, ast.Name) and target.value.id == "config":
            if target.attr == "link_order_callback" and isinstance(value, ast.Name) and value.id in self.calls:
                return
            if target.attr not in SETTINGS:
                raise No(f"it changes how the project is built (config.{target.attr[:40]})")
            if target.attr in TAGS and not (isinstance(value, ast.Constant) and isinstance(value.value, str)
                                            and TAG.fullmatch(value.value) and ".." not in value.value):
                raise No(f"config.{target.attr} is not a plain version")
            if target.attr == "linker_version" and not (isinstance(value, ast.Constant) and COMPILER.fullmatch(str(value.value))
                                                        and ".." not in value.value):
                raise No("the linker version is not a plain version")
            self.pure(value)
            return
        raise No("it sets something that is not a setting")

    def function(self, node: ast.FunctionDef) -> None:
        if node.name in FIXED or node.name.startswith("__") or node.decorator_list:
            raise No(f"the function {node.name[:40]!a} is not a plain helper")
        spec = node.args
        arguments = [*getattr(spec, "posonlyargs", []), *spec.args, *spec.kwonlyargs, *filter(None, (spec.vararg, spec.kwarg))]
        for argument in arguments:
            self.annotation(argument.annotation)
        self.annotation(node.returns)
        for default in (*spec.defaults, *filter(None, spec.kw_defaults)):
            self.pure(default)
        body = node.body
        if isinstance(body[0], ast.Expr) and isinstance(body[0].value, ast.Constant):
            body = body[1:]
        if len(body) != 1 or not isinstance(body[0], ast.Return) or body[0].value is None:
            raise No(f"the function {node.name[:40]!a} does more than return settings")
        self.pure(body[0].value, frozenset(argument.arg for argument in arguments))
        self.names.discard(node.name)
        self.calls.add(node.name)

    def learn(self, node: ast.stmt) -> None:
        """What a template statement defines, so that settings may use it."""
        if isinstance(node, ast.FunctionDef):
            self.calls.add(node.name)
        for part in ast.walk(node):
            targets = part.targets if isinstance(part, ast.Assign) else []
            for target in targets:
                if isinstance(target, ast.Name) and target.id not in FIXED:
                    self.names.add(target.id)
                    if isinstance(part.value, ast.List):
                        self.lists.add(target.id)

    def is_known(self, node: ast.stmt) -> bool:
        return digest(canonical(node)) in self.known

    def setting(self, node: ast.stmt) -> None:
        if isinstance(node, ast.Assign):
            for target in node.targets:
                self.assign(target, node.value)
        elif isinstance(node, ast.AnnAssign) and node.value is not None:
            self.annotation(node.annotation)
            self.assign(node.target, node.value)
        elif isinstance(node, ast.AugAssign) and isinstance(node.op, ast.Add):
            if not self.pure(node.value):
                raise No("a setting is computed")
            self.extendable(node.target)
        elif isinstance(node, ast.Expr) and isinstance(node.value, ast.Constant):
            pass
        elif isinstance(node, ast.Pass):
            pass
        elif isinstance(node, ast.Expr) and isinstance(node.value, ast.Call) and isinstance(node.value.func, ast.Attribute):
            call = node.value
            if call.func.attr not in ("append", "extend") or call.keywords or len(call.args) != 1:
                raise No("it calls a function")
            self.extendable(call.func.value)
            self.pure(call.args[0])
        elif isinstance(node, ast.If):
            self.pure(node.test)
            for child in (*node.body, *node.orelse):
                if self.is_known(child):
                    self.learn(child)
                else:
                    self.setting(child)
        elif isinstance(node, ast.FunctionDef):
            self.function(node)
        elif isinstance(node, (ast.Import, ast.ImportFrom)):
            raise No("it loads extra Python code")
        else:
            raise No("it holds program code that is not part of the template")

    def extendable(self, target: ast.AST) -> None:
        if isinstance(target, ast.Name) and target.id in self.lists:
            return
        if (isinstance(target, ast.Attribute) and isinstance(target.value, ast.Name) and target.value.id == "config"
                and target.attr in SETTINGS - TAGS - {"linker_version"}):
            return
        raise No("it changes something that is not a list of settings")

    def run(self, tree: ast.Module) -> tuple[list[str], list[str]]:
        problems, skeleton = [], []
        for node in tree.body:
            if self.is_known(node):
                self.learn(node)
                skeleton.append(digest(canonical(node)))
                continue
            try:
                self.setting(node)
                if isinstance(node, ast.FunctionDef):
                    skeleton.append(digest(canonical(node)))
            except No as why:
                problems.append(f"line {node.lineno}: {why}")
                skeleton.append(digest(canonical(node)))
                if self.trusting:
                    self.learn(node)
        return problems, skeleton


def check(source: bytes, known: dict) -> dict:
    failed = {"ok": False, "problems": ["configure.py could not be read as Python"], "skeleton": hashlib.sha256(source).hexdigest()}
    if len(source) > LIMIT:
        return {**failed, "problems": ["configure.py is too long to check"]}
    try:
        tree = ast.parse(source.decode("utf-8"))
        statements = set(known["statements"])
        problems, _ = Checker(statements).run(tree)
        if not any(isinstance(n, ast.If) and "generate_build" in ast.dump(n) and digest(canonical(n)) in statements for n in tree.body):
            problems.append("the template's last step is missing or changed")
        _, skeleton = Checker(statements, trusting=True).run(tree)
    except (SyntaxError, ValueError, RecursionError, MemoryError):
        return failed
    return {"ok": not problems, "problems": problems[:5] + ([f"and {len(problems) - 5} more"] if len(problems) > 5 else []),
            "skeleton": digest(skeleton)}


def learn(template: Path) -> dict:
    """Every published version of the template: hashes only, no code is copied."""
    git = lambda *args: subprocess.run(["git", "-C", str(template), *args], capture_output=True, check=False)
    statements, files = set(), {}
    for name in ("configure.py", *SCRIPTS):
        blobs = set()
        for commit in git("log", "--format=%H", "HEAD", "--", name).stdout.decode().split():
            shown = git("show", f"{commit}:{name}")
            if shown.returncode:
                continue
            blobs.add(git("rev-parse", f"{commit}:{name}").stdout.decode().strip())
            if name == "configure.py":
                statements |= {digest(canonical(node)) for node in ast.parse(shown.stdout.decode()).body}
        if name != "configure.py":
            files[name] = sorted(blobs)
    head = git("rev-parse", "HEAD").stdout.decode().strip()
    return {"template": "encounter/dtk-template", "commit": head, "files": files, "statements": sorted(statements)}


def main() -> int:
    if len(sys.argv) == 3 and sys.argv[1] == "--learn":
        print(json.dumps(learn(Path(sys.argv[2])), indent=1))
        return 0
    try:
        import resource
        resource.setrlimit(resource.RLIMIT_AS, (2 << 30, 2 << 30))
        resource.setrlimit(resource.RLIMIT_CPU, (30, 30))
    except (ImportError, ValueError, OSError):
        pass
    known = json.loads((Path(__file__).resolve().parent / "known.json").read_text(encoding="utf-8"))
    print(json.dumps(check(sys.stdin.buffer.read(LIMIT + 1), known)))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
