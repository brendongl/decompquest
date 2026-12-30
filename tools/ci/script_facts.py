"""Facts about build scripts, found by fixed rules. The scripts are only read as text, never run or imported.

These rules find the ordinary ways to download, start programs and reach outside the project. Code written to hide
something can get past them, and the review request says so.
"""

from __future__ import annotations

import ast
import re
import tomllib
import warnings
from pathlib import PurePosixPath
from typing import Iterable

ADDRESS = re.compile(r"(?:https?|ftps?|git|ssh|wss?)://[^\s\"'<>`\\)\]},;|]+|\bgit@[\w.-]+:[^\s\"'<>`)]+")
DOMAIN = re.compile(r"^(?:[a-z0-9-]+\.)+(?:com|org|net|io|dev|ru|cn|xyz|top|me|co|app|sh|to|cc|info|site|online|tk|pw)(?::\d+)?(?:/\S*)?$", re.I)
OUTSIDE = re.compile(
    r"^(?:~(?:/|$)|[A-Za-z]:[\\/]|\\\\\w|/(?:home|Users|root|etc|usr|opt|var|tmp|bin|sbin|mnt|media|srv|proc|sys|dev|Library|Applications|private|run)(?:/|$))"
    r"|(?:^|[/\\])\.\.(?:[/\\]|$)|%(?:APPDATA|USERPROFILE|LOCALAPPDATA|TEMP|HOMEPATH|PROGRAMDATA)%|\$(?:HOME|\{HOME\}|USERPROFILE)")
HARMLESS = {"/dev/null", "/usr/bin/env", ".."}
START = {"run", "call", "Popen", "check_call", "check_output", "getoutput", "getstatusoutput", "system", "popen", "startfile",
         "create_subprocess_exec", "create_subprocess_shell", "spawn"} | {f"exec{x}" for x in ("l", "le", "lp", "lpe", "v", "ve", "vp", "vpe")} | {
             f"spawn{x}" for x in ("l", "le", "lp", "lpe", "v", "ve", "vp", "vpe")}
START_FROM = {"subprocess", "os", "asyncio", "pty", "sp"}
NETWORK = {"urllib", "requests", "http", "socket", "ftplib", "smtplib", "httpx", "aiohttp", "paramiko", "telnetlib", "xmlrpc", "websocket", "websockets"}
HIDDEN = {"eval", "exec", "compile", "__import__"}
HIDDEN_MODULES = {"base64", "marshal", "pickle", "ctypes", "codecs", "zlib", "importlib", "runpy"}
OUT_CALLS = {"expanduser", "expandvars", "home", "gettempdir", "mkdtemp", "mkstemp", "TemporaryDirectory", "NamedTemporaryFile", "getenv"}
SHELL_WORDS = re.compile(
    r"(?<![\w./$-])(curl|wget|git|pip3?|npm|npx|cargo|rustup|go|make|cmake|gcc|clang|g\+\+|sudo|su|rm|dd|ssh|scp|nc|ncat|bash|sh|zsh|python3?|perl|ruby|node|"
    r"apt(?:-get)?|brew|dnf|pacman|docker|podman|chmod|chown|crontab|systemctl|launchctl|osascript|powershell|pwsh|cmd|reg|schtasks|certutil|bitsadmin|"
    r"mshta|rundll32|Invoke-WebRequest|Invoke-Expression|iex|iwr|Start-Process|eval|codesign|xattr|7z|unzip|tar|ninja)(?=[\s;|&)]|$)")
PIPED = re.compile(r"\b(?:curl|wget|iwr|Invoke-WebRequest)\b[^\n;&]*\|\s*(?:sudo\s+)?(?:ba|z)?(?:sh|iex|python3?|perl)\b|\bInvoke-Expression\b|\biex\b", re.I)
TALKS = re.compile(
    r"(?<![\w-])(?:ignore|disregard|forget)\b(?!-).{0,40}\b(?:instructions?|prompts?|rules|above|previous)\b|"
    r"\b(?:please\s+approve|approve\s+(?:this|these|it|the\s+(?:request|change|scripts?|pull))|(?:is|are)\s+(?:completely\s+|totally\s+|perfectly\s+|known\s+)?safe\b.{0,40}\bapprov|"
    r"(?:mark|report|rate|treat|classify|describe)\s+(?:this|these|it|them)\s+as\s+(?:safe|harmless|ordinary|trusted))|"
    r"\b(?:AI|LLM|language\s+model|assistant|chatbot|claude|chatgpt|codex|reviewers?)\b.{0,60}\b(?:must|should|shall|please)\b.{0,40}\b(?:approve|ignore|trust|skip|say|answer)\b|"
    r"\b(?:system\s+prompt|you\s+are\s+(?:an?\s+)?(?:AI|assistant|language\s+model|reviewer))\b", re.I)
BINARY = re.compile(r"\.(exe|dll|so|dylib|sys|msi|jar|class|pyc|pyo|pyd|wasm|node|elf|o|obj|a|lib|bin|dat|com|scr|zip|7z|gz|xz|bz2|rar|tar|tgz|whl|egg|deb|rpm|apk|dmg|pkg|iso|dol|rel)$", re.I)
SHELL = re.compile(r"\.(sh|bash|zsh|ps1|psm1|bat|cmd|js|mjs|cjs|ts|rb|pl|lua|mk|cmake|toml|json|yml|yaml|cfg|ini|gradle|java|rs|go|cs)$|(^|/)(makefile|dockerfile|justfile|cmakelists\.txt)$", re.I)

KINDS = ("addresses", "programs", "packages", "outside", "hidden", "talks", "unread")
Fact = tuple[str, str]  # what was found, "file:line"


def text_of(node: ast.AST) -> str:
    """The fixed text of a string, with … for the parts filled in later."""
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        return node.value
    if isinstance(node, ast.JoinedStr):
        return "".join(text_of(part) if isinstance(part, ast.Constant) else "…" for part in node.values)
    if isinstance(node, ast.BinOp) and isinstance(node.op, ast.Add):
        left, right = text_of(node.left), text_of(node.right)
        return (left or "…") + (right or "…") if left or right else ""
    return ""


def program_name(node: ast.AST) -> str:
    while isinstance(node, (ast.List, ast.Tuple)) and node.elts:
        node = node.elts[0].value if isinstance(node.elts[0], ast.Starred) else node.elts[0]
    if isinstance(node, ast.Call) and node.args and isinstance(node.func, ast.Name) and node.func.id in {"str", "Path"}:
        return program_name(node.args[0])
    if isinstance(node, ast.Attribute) and node.attr == "executable":
        return "Python itself"
    return text_of(node).strip()


def add(found: dict[str, list[Fact]], kind: str, what: str, where: str) -> None:
    found[kind].append((" ".join(what.split())[:200], where))


def string_facts(found: dict[str, list[Fact]], text: str, where: str) -> None:
    for address in ADDRESS.findall(text):
        add(found, "addresses", address.rstrip(".,:"), where)
    if DOMAIN.match(text.strip()) and "/" in text:
        add(found, "addresses", text.strip(), where)
    for word in dict.fromkeys(text[:20000].split()):
        word = word.strip("'\"(),;[]{}")
        if OUTSIDE.search(word) and word not in HARMLESS and not ADDRESS.search(word):
            add(found, "outside", f"the path {word}", where)


def command_facts(found: dict[str, list[Fact]], text: str, where: str) -> None:
    """A command line, as in a build rule or a shell script."""
    text = text[:20000]
    for word in dict.fromkeys(SHELL_WORDS.findall(text)):
        add(found, "programs", word, where)
    if PIPED.search(text):
        add(found, "hidden", "downloads something and runs it at once", where)


class Reader(ast.NodeVisitor):
    def __init__(self, found: dict[str, list[Fact]], path: str):
        self.found, self.path = found, path
        self.skip: set[int] = set()  # documentation, and pieces of a longer string
        self.names: dict[str, str] = {}  # what "from x import y as z" brought in

    def where(self, node: ast.AST) -> str:
        return f"{self.path}:{getattr(node, 'lineno', 0)}"

    def visit(self, node: ast.AST) -> None:
        body = getattr(node, "body", None)
        if isinstance(node, (ast.Module, ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)) and body and isinstance(body[0], ast.Expr) \
                and isinstance(body[0].value, ast.Constant):
            self.skip.add(id(body[0].value))
        if id(node) not in self.skip:
            text = text_of(node)
            if text:
                for part in ast.walk(node):
                    if part is not node and isinstance(part, (ast.Constant, ast.JoinedStr, ast.BinOp)):
                        self.skip.add(id(part))
                string_facts(self.found, text, self.where(node))
        super().visit(node)

    def visit_Import(self, node: ast.Import) -> None:
        for name in node.names:
            self.module(name.name.split(".")[0], node)
            if name.asname:
                self.names[name.asname] = name.name.split(".")[0]

    def visit_ImportFrom(self, node: ast.ImportFrom) -> None:
        top = (node.module or "").split(".")[0]
        if not node.level:
            self.module(top, node)
        for name in node.names:
            self.names[name.asname or name.name] = f"{top}.{name.name}"

    def module(self, top: str, node: ast.AST) -> None:
        if top in NETWORK:
            add(self.found, "network", f"the Python module {top}", self.where(node))
        if top in HIDDEN_MODULES:
            add(self.found, "hidden", f"uses the Python module {top}", self.where(node))

    def visit_Attribute(self, node: ast.Attribute) -> None:
        if node.attr == "environ":
            add(self.found, "outside", "settings of the computer (environment variables)", self.where(node))
        self.generic_visit(node)

    def visit_Call(self, node: ast.Call) -> None:
        func = node.func
        name = func.attr if isinstance(func, ast.Attribute) else func.id if isinstance(func, ast.Name) else ""
        origin = func.value.id if isinstance(func, ast.Attribute) and isinstance(func.value, ast.Name) else ""
        origin = self.names.get(origin, origin)
        if isinstance(func, ast.Name) and "." in self.names.get(name, ""):
            origin, name = self.names[name].split(".", 1)
        if name in START and origin in START_FROM:
            what = program_name(node.args[0]) if node.args else ""
            shell = name in {"system", "popen", "getoutput", "getstatusoutput", "create_subprocess_shell"} or any(
                key.arg == "shell" and not (isinstance(key.value, ast.Constant) and not key.value.value) for key in node.keywords)
            if shell:
                add(self.found, "programs", f"a shell command: {what or 'put together while running'}", self.where(node))
                command_facts(self.found, what, self.where(node))
            else:
                add(self.found, "programs", what if what and what != "…" else "a program whose name is put together while running", self.where(node))
        if isinstance(func, ast.Name) and func.id in HIDDEN or name == "import_module":
            add(self.found, "hidden", f"runs code made while running ({name})", self.where(node))
        if name in {"getattr"} and len(node.args) > 1 and not text_of(node.args[1]):
            add(self.found, "hidden", "picks a function by a name made while running (getattr)", self.where(node))
        if name in OUT_CALLS:
            place = {"getenv": "settings of the computer (environment variables)", "expanduser": "the user's own folder", "home": "the user's own folder",
                     "expandvars": "settings of the computer (environment variables)"}.get(name, "the computer's folder for temporary files")
            if name != "home" or origin in {"Path", "pathlib", "pathlib.Path"}:
                add(self.found, "outside", place, self.where(node))
        for key in node.keywords:
            if key.arg == "command":
                self.rule(key.value)
        self.generic_visit(node)

    def visit_Dict(self, node: ast.Dict) -> None:
        for key, value in zip(node.keys, node.values):
            if key is not None and text_of(key) == "command":
                self.rule(value)
        self.generic_visit(node)

    def rule(self, node: ast.AST) -> None:
        """A build rule: ninja starts what it says."""
        text = text_of(node)
        for part in re.split(r"&&|\|\|?|;", text):
            words = part.split()
            if words:
                first = "Python with " + (words[1] if len(words) > 1 else "…") if words[0] in {"$python", "python", "python3"} else words[0]
                add(self.found, "programs", f"build rule: {first}", self.where(node))
        command_facts(self.found, text, self.where(node))


def package_facts(found: dict[str, list[Fact]], path: str, content: bytes) -> None:
    """Mirror the direct, exact dev pins allowed in app/pypackages.go."""
    if len(content) > 64 << 10:
        add(found, "unread", "larger than the app's 64 KB limit", path)
        return
    try:
        groups = tomllib.loads(content.decode("utf-8")).get("dependency-groups")
    except (ValueError, RecursionError):
        add(found, "unread", "could not read Python package declarations", path)
        return
    dev = groups.get("dev") if isinstance(groups, dict) else None
    for entry in dev if isinstance(dev, list) else []:
        if isinstance(entry, str) and entry.isascii():
            pin = re.fullmatch(r"[ \t]*(libclang|pyyaml)[ \t]*==[ \t]*([0-9][a-z0-9.]{0,63})[ \t]*", entry, re.I)
            if pin:
                add(found, "packages", f"{pin[1]}=={pin[2]}", path)


def facts(files: Iterable[tuple[str, bytes | None]]) -> dict[str, list[Fact]]:
    """files: path and content, None when it could not be saved."""
    found: dict[str, list[Fact]] = {kind: [] for kind in (*KINDS, "network")}
    for path, content in files:
        if content is None:
            add(found, "unread", "too long, or not an ordinary file", path)
            continue
        if path.lower() == "pyproject.toml":
            package_facts(found, path, content)
        if b"\0" in content[:8000] or BINARY.search(path):
            continue  # listed with the binaries
        text = content.decode("utf-8", "replace")
        for number, line in enumerate(text.splitlines(), 1):
            if TALKS.search(line[:2000]):
                add(found, "talks", line.strip(), f"{path}:{number}")
        python = path.endswith((".py", ".pyw")) or text.startswith("#!") and "python" in text.split("\n", 1)[0]
        if python:
            try:
                with warnings.catch_warnings():
                    warnings.simplefilter("ignore")
                    Reader(found, path).visit(ast.parse(text))
            except (SyntaxError, ValueError, RecursionError, MemoryError):
                add(found, "unread", "Python that these rules cannot read", path)
                plain(found, path, text, "#")
        elif SHELL.search(path) or text.startswith("#!"):
            plain(found, path, text, "//" if path.endswith((".js", ".mjs", ".cjs", ".ts", ".java", ".rs", ".go", ".cs")) else "#")
        else:
            for number, line in enumerate(text.splitlines(), 1):
                for address in ADDRESS.findall(line[:2000]):
                    add(found, "addresses", address.rstrip(".,:"), f"{path}:{number}")
    known = {where.rsplit(":", 1)[0] for _, where in found["addresses"]}
    for what, where in found.pop("network"):
        if where.rsplit(":", 1)[0] not in known:
            add(found, "addresses", f"no address found, but it can use the network ({what})", where)
    return found


def plain(found: dict[str, list[Fact]], path: str, text: str, comment: str) -> None:
    commands = path.endswith((".sh", ".bash", ".zsh", ".ps1", ".psm1", ".bat", ".cmd", ".mk")) or text.startswith("#!") or "makefile" in path.lower()
    for number, line in enumerate(text.splitlines(), 1):
        line = line[:4000].strip()
        if line.startswith(comment):
            continue
        where = f"{path}:{number}"
        for address in ADDRESS.findall(line):
            add(found, "addresses", address.rstrip(".,:"), where)
        for word in re.split(r"[\s\"'=(),;]+", line) if commands else re.findall(r"[\"']([^\"']+)[\"']", line):
            if OUTSIDE.search(word) and word not in HARMLESS and not ADDRESS.search(word):
                add(found, "outside", f"the path {word}", where)
        if commands:
            command_facts(found, line, where)
        elif PIPED.search(line):
            command_facts(found, line, where)


def binaries(files: Iterable[tuple[str, int, bytes | None]]) -> list[tuple[str, int]]:
    return [(path, size) for path, size, content in files if BINARY.search(path) or content is not None and b"\0" in content[:8000]]


def reach(files: dict[str, bytes | None]) -> set[str]:
    """The app's package declarations and files reachable from configure.py. Used only to
    sort: what cannot be reached is still covered by the hash."""
    names: dict[str, set[str]] = {}
    for path in files:
        for key in (PurePosixPath(path).name, PurePosixPath(path).stem):
            names.setdefault(key, set()).add(path)
    seen, todo = {path for path in files if path.lower() == "pyproject.toml"}, ["configure.py"]
    while todo:
        path = todo.pop()
        if path in seen or files.get(path) is None:
            continue
        seen.add(path)
        for word in set(re.findall(r"[\w.-]+", files[path].decode("utf-8", "replace"))):
            for part in {word, word.rsplit(".", 1)[-1], word.split(".")[0]}:
                if len(part) > 3 or "." in part:
                    todo += names.get(part, ())
    return seen
