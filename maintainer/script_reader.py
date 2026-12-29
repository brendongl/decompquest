"""An AI's reading of build scripts that wait for the owner, and the note to the owner that a request is there.

tools/ci/review_requests.py opens these requests on GitHub's machines with facts from fixed rules. The AI runs here,
because the signed-in AI account is here and a public repository's job should not hold a key for one. It is only advice:
this module can change nothing but the text between the two marks, never merges and never closes, and a request without
an AI's reading is complete.
"""

from __future__ import annotations

import datetime as dt
import difflib
import hashlib
import json
import re
import secrets
import shlex
import subprocess
import unicodedata
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import TYPE_CHECKING, Any, Callable

if __package__:
    from . import agent
else:
    import agent

if TYPE_CHECKING:
    from .controller import Controller

PREFIX = "review/"
AUTHORS = {"app/github-actions", "github-actions[bot]", "github-actions"}  # how gh and GitHub's two APIs name the job
START, END = "<!-- decompquest-ai:start -->", "<!-- decompquest-ai:end -->"
WAITING = "_No AI has read them yet."
HIDDEN = re.compile(r"^<!-- decompquest-scripts (\{[^\n]*\}) -->$", re.MULTILINE)
REPO = re.compile(r"[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}")
COMMIT = re.compile(r"[0-9a-f]{40}")
MOST_BYTES = 300_000
TRIES = 3


def is_request(pull: dict[str, Any]) -> bool:
    return str(pull.get("headRefName", "")).startswith(PREFIX) and pull.get("isCrossRepository") is False \
        and (pull.get("author") or {}).get("login") in AUTHORS


def request_data(body: str) -> dict[str, Any]:
    found = HIDDEN.findall(body.replace("\r\n", "\n"))
    try:
        data = json.loads(found[-1]) if found else None
    except ValueError:
        return {}
    if not isinstance(data, dict) or data.get("v") != 1 or not REPO.fullmatch(str(data.get("repo"))) or not COMMIT.fullmatch(str(data.get("commit"))):
        return {}
    if data.get("before") and not COMMIT.fullmatch(str(data["before"])):
        return {}
    return data


def fetch(repo: str, commit: str, path: str) -> bytes | None:
    """One file of a public repository, or None if it is not there. No login goes along."""
    parts = path.split("/")
    if any(part in ("", ".", "..") for part in parts):
        return None
    url = f"https://raw.githubusercontent.com/{repo}/{commit}/" + "/".join(urllib.parse.quote(part, safe="") for part in parts)
    try:
        with urllib.request.urlopen(urllib.request.Request(url, headers={"User-Agent": "DecompQuest"}), timeout=30) as response:
            return response.read(MOST_BYTES + 1)
    except urllib.error.HTTPError as error:
        if error.code == 404:
            return None
        raise


def evidence(data: dict[str, Any], mark: str, get: Callable[[str, str, str], bytes | None] = fetch) -> tuple[str, int, int]:
    """The scripts as one text, how many files are in it and how many are left out."""
    parts, size, left = [], 0, int(data.get("left") or 0)
    for path, sha, changed in data["files"]:
        content = get(data["repo"], data["commit"], path)
        if content is None or hashlib.sha1(b"blob %d\0" % len(content) + content).hexdigest() != sha:
            left += 1  # not the file the facts are about
            continue
        text = content.decode("utf-8", "replace")
        if changed and data.get("before"):
            old = get(data["repo"], data["before"], path)
            if old is not None:
                difference = difflib.unified_diff(old.decode("utf-8", "replace").splitlines(), text.splitlines(), "before", "now", n=3, lineterm="")
                text += f"\n{mark} what changed in this file\n" + "\n".join(difference)
        if size + len(text) > MOST_BYTES:
            left += 1
            continue
        size += len(text)
        parts.append(f"{mark} file {json.dumps(path)}{' (new or changed)' if changed else ''}\n{text}\n{mark} end of file")
    intro = f"{mark} project {json.dumps(data['repo'])}, " + ("a newer version of scripts people run now" if data.get("before") else "new to DecompQuest")
    return "\n".join([intro, f"{mark} files left out: {left}", *parts]), len(parts), left


def plain(text: object, most: int) -> str:
    """The AI's words as ordinary text. It read a stranger's file, so nothing it writes may become a link, a mention,
    a picture, a heading or one of our marks."""
    kept = "".join(" " if unicodedata.category(c) in {"Cc", "Zl", "Zp"} else "" if unicodedata.category(c)[0] == "C" else c for c in str(text or "")[:5000])
    kept = " ".join(kept.split())
    kept = kept if len(kept) <= most else kept[:most - 1].rstrip() + "…"
    kept = re.sub(r"\b[a-z][a-z0-9+.-]*://", "", kept, flags=re.IGNORECASE)
    kept = re.sub(r"\bwww\.", "www . ", kept, flags=re.IGNORECASE).replace("@", "(at)")
    kept = re.sub(r"#(?=\d)|\bGH-(?=\d)", "no. ", kept, flags=re.IGNORECASE)  # GitHub would link or even close an issue
    return re.sub(r"([\\`*_{}\[\]()#+\-!|<>~&])", r"\\\1", kept)


ADVICE = {
    "nothing unusual": "It found nothing unusual.",
    "look closer": "It suggests a closer look before you say yes.",
    "do not approve": "**It advises against a yes.**",
}


def rendered(answer: dict[str, Any], engine: str, read: int, left: int) -> str:
    lines = [f"{ADVICE.get(str(answer.get('advice')), ADVICE['look closer'])} ({engine}, {read} files read" + (f", {left} not read" if left else "") + ")", "",
             f"**What the scripts do:** {plain(answer.get('what_they_do'), 700)}", "", f"**What changed:** {plain(answer.get('what_changed'), 700)}", ""]
    worries = answer.get("worries") if isinstance(answer.get("worries"), list) else []
    lines += [f"- {plain(worry.get('file'), 100)}, line {int(worry.get('line') or 0)}: {plain(worry.get('why'), 300)}" for worry in worries[:8] if isinstance(worry, dict)]
    return "\n".join(lines).rstrip()


def put_in(body: str, text: str) -> str | None:
    """body with text between the two marks. Everything else stays, byte for byte."""
    if body.count(START) != 1 or body.count(END) != 1 or START in text or END in text:
        return None
    before, rest = body.split(START)
    if END not in rest:
        return None
    return before + START + "\n" + text + "\n" + END + rest.split(END, 1)[1]


def write(controller: "Controller", number: int, sha: str, text: str) -> None:
    """Read the request again first: it may have been closed, or its facts brought up to date."""
    controller.auth_preflight()
    pull = json.loads(controller.run(["gh", "api", f"repos/{controller.repo}/pulls/{number}"]))
    body = put_in(str(pull.get("body") or ""), text)
    if pull.get("state") != "open" or request_data(str(pull.get("body") or "")).get("scripts") != sha or body is None:
        controller.log("script_request_changed", number=number)
        return
    controller.run(["gh", "api", "--method", "PATCH", f"repos/{controller.repo}/pulls/{number}", "--input", "-"], input_text=json.dumps({"body": body}))


def notify(controller: "Controller", title: str, url: str) -> bool:
    """The installer's own command, from the settings file outside the repository: it gets the title and the link."""
    command = controller.config.get("notify_command")
    if not command:
        return False
    words = [str(word) for word in command] if isinstance(command, list) else shlex.split(str(command))
    words[0] = str(Path(words[0]).expanduser())
    title = " ".join("".join(c for c in title if unicodedata.category(c)[0] != "C").split())[:200].lstrip("-")
    done = subprocess.run([*words, title, url], env=agent._safe_env(), stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=60)
    controller.log("owner_told", url=url, exit=done.returncode)
    return done.returncode == 0


def handle(controller: "Controller", pulls: list[dict[str, Any]], *, complete: bool = True) -> None:
    """Read each request once. No failure here may stop the controller or change a decision."""
    state = controller.state.setdefault("script_requests", {})
    if complete:
        numbers = {str(pull["number"]) for pull in pulls}
        for old in [key for key in state if key not in numbers and key != "told"]:
            del state[old]
    today = dt.datetime.now(dt.timezone.utc).date().isoformat()
    for pull in pulls:
        number = int(pull["number"])
        try:
            data = request_data(str(pull.get("body") or ""))
            if not data:
                controller.log("script_request_unreadable", number=number)
                continue
            mine = state.setdefault(str(number), {"tries": 0})
            if WAITING in str(pull["body"]) and mine["tries"] < TRIES:
                read(controller, number, data, mine, today)
            told = state.setdefault("told", {})
            # A team can change its scripts every hour. One note a day for each project is enough.
            if told.get(data["repo"]) != today and mine.get("told", 0) < TRIES and controller.config.get("notify_command") and not controller.dry_run:
                mine["told"] = mine.get("told", 0) + 1
                if notify(controller, str(pull.get("title", "")), str(pull.get("url", ""))):
                    told[data["repo"]] = today
                    mine["told"] = TRIES
        except Exception as error:  # deliberately broad, see above
            controller.log("script_request_failed", number=number, error=str(error)[-400:])
        controller.save()


def read(controller: "Controller", number: int, data: dict[str, Any], mine: dict[str, Any], today: str) -> None:
    day = controller.state.setdefault("script_reads", {"date": today, "count": 0})
    if day["date"] != today:
        day.update(date=today, count=0)
    if day["count"] >= int(controller.config.get("max_script_reads_per_day", 10)):
        controller.log("script_reads_used_up", number=number)
        return
    if controller.dry_run:
        controller.log("dry_run_script_read", number=number)
        return
    day["count"] += 1
    mine["tries"] += 1
    controller.save()
    mark = "DATA-" + secrets.token_hex(12)  # nobody can write it into a script beforehand
    try:
        text, count, left = evidence(data, mark)
        answer = agent.read_scripts(text, mark)
        write(controller, number, data["scripts"], rendered(answer, "Codex" if agent.ENGINE["name"] == "codex" else "Claude", count, left))
        mine["tries"] = TRIES
        controller.log("scripts_read", number=number, advice=str(answer.get("advice")), files=count, left=left)
    except Exception as error:
        controller.log("script_read_failed", number=number, tries=mine["tries"], error=str(error)[-400:])
        if mine["tries"] >= TRIES:
            write(controller, number, data["scripts"], "No AI could read them. The facts above do not need it.")
