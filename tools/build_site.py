#!/usr/bin/env python3
"""Build the public website into one folder.

"mode" in site/site.json is the only switch. "preview" keeps today's front page. "launch" publishes the launch page
and is refused while any PLACEHOLDER is left in the launch text, so nothing goes out half finished.

  python3 tools/build_site.py --record record.json --out _site
  python3 tools/build_site.py --record record.json --out _site --mode launch --draft   (look at it locally)
  python3 tools/build_site.py --set-mode launch                                         (go live: also swaps README.md)
"""

from __future__ import annotations

import argparse
import datetime as dt
import html
import json
import re
import shutil
import statistics
from pathlib import Path
from typing import Any
from urllib.parse import quote, unquote, urlsplit

ROOT = Path(__file__).resolve().parents[1]
SITE = ROOT / "site"
CONFIG = SITE / "site.json"
LAUNCH_README = ROOT / "docs/launch/README.launch.md"
MODES = ("preview", "launch")
PLACEHOLDER = re.compile(r"<!-- PLACEHOLDER ([a-z0-9-]+):")
ENOUGH_FOR_TYPICAL = 5  # fewer linked issues than this is not a typical time
LATEST = 10
esc = html.escape


class SiteError(RuntimeError):
    pass


# ---------- small helpers ----------

def when(value: str) -> dt.datetime:
    return dt.datetime.fromisoformat(value.replace("Z", "+00:00")).astimezone(dt.timezone.utc)


def day(value: str) -> str:
    moment = when(value)
    return f"{moment.day} {moment:%B %Y}"


def moment_text(value: str) -> str:
    return f"{day(value)}, {when(value):%H:%M} UTC"


def count(number: int, one: str, many: str | None = None) -> str:
    return f"{number} {one if number == 1 else many or one + 's'}"


def duration(seconds: float) -> str:
    if seconds < 90:
        return "about a minute"
    if seconds < 90 * 60:
        return f"{round(seconds / 60)} minutes"
    if seconds < 36 * 3600:
        return f"{round(seconds / 3600)} hours"
    return f"{round(seconds / 86400)} days"


def link(url: str, text: str) -> str:
    return f'<a href="{esc(url)}">{esc(text)}</a>'


def fill(template: str, **values: str) -> str:
    for key, value in values.items():
        template = template.replace("{{" + key + "}}", value)
    return template


# ---------- FAQ: the small part of Markdown that docs/FAQ.md uses ----------

def inline(text: str) -> str:
    text = esc(text, quote=False)
    text = re.sub(r"`([^`]+)`", r"<code>\1</code>", text)
    text = re.sub(r"\*\*([^*]+)\*\*", r"<strong>\1</strong>", text)
    text = text.replace("https://decompquest.com/", "")
    return re.sub(r"\[([^\]]+)\]\(([^)\s]+)\)", lambda found: f'<a href="{found.group(2)}">{found.group(1)}</a>', text)


def slug(heading: str) -> str:
    return re.sub(r"[^a-z0-9]+", "-", heading.lower()).strip("-")


def faq(markdown: str, name: str = "Questions and answers", contents: str = "Questions") -> str:
    title, *sections = re.split(r"(?m)^## ", markdown)
    intro = " ".join(title.split("\n", 1)[1].split())
    items, answers = [], []
    for section in sections:
        heading, body = section.split("\n", 1)
        items.append(f'<li><a href="#{slug(heading)}">{inline(heading)}</a></li>')
        blocks = []
        for block in re.split(r"\n\s*\n", body.strip()):
            code = re.fullmatch(r"```\w*\n(.*)\n```", block.strip(), re.S)
            if code:
                blocks.append(f'<pre class="file-text">{esc(code[1], quote=False)}</pre>')
                continue
            # A list may follow its introduction without a blank line.
            lead, *points = re.split(r"(?m)^- ", block)
            if lead.strip():
                blocks.append(f"<p>{inline(' '.join(lead.split()))}</p>")
            if points:
                blocks.append("<ul>" + "".join(f"<li>{inline(' '.join(point.split()))}</li>" for point in points) + "</ul>")
        answers.append(f'<section id="{slug(heading)}"><h2>{inline(heading)}</h2>{"".join(blocks)}</section>')
    return (f'<div class="page faq-page"><header class="page-head"><h1>{esc(name)}</h1><p>{inline(intro)}</p></header>'
            f'<nav class="contents" aria-label="{esc(contents)}"><ul>{"".join(items)}</ul></nav>'
            f'<div class="answers">{"".join(answers)}</div></div>')


# ---------- teams that said yes ----------

# Match launchEntry.check in app/handin_policy.go. A malformed row must never
# promote a team, even if another row for the same id would have passed.
TEXT_LIMITS = {"pauseReason": 200, "extraCheck": 200, "aiConditions": 200, "contact": 40,
               "progressUrl": 200, "claimTitle": 120, "pullTitle": 120}
RULE_FIELDS = {"id", "repo", "consent", "consentUrl", "maxOpen", "batch", "paused", "rules",
               "claimIssue", "branchPrefix", "targetBranch", "doNotTouch", *TEXT_LIMITS}


def consent_link(repo: str, url: str) -> bool:
    if not (isinstance(repo, str) and re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repo)
            and ".." not in repo and "." not in repo.split("/")):
        return False
    if not isinstance(url, str) or not url.startswith("https://github.com/") or not url.isprintable():
        return False
    path = urlsplit(url).path
    decoded = unquote(path)
    return (decoded.lower().startswith(f"/{repo.lower()}/") and ".." not in decoded and "\\" not in decoded
            and not re.search(r"%(?![0-9a-fA-F]{2})", path))


def promotable(row: dict) -> bool:
    def plain(value, limit):
        return isinstance(value, str) and value.isprintable() and len(value.encode()) <= limit

    if (row.keys() - RULE_FIELDS or row.get("consent") != "agreed" or row.get("paused", False) is not False
            or type(row.get("claimIssue", False)) is not bool
            or not re.fullmatch(r"[a-z0-9][a-z0-9_-]{0,40}", row["id"])
            or not consent_link(row.get("repo"), row.get("consentUrl"))):
        return False
    for name, low, high in (("maxOpen", 0, 10), ("batch", 1, 50)):
        value = row.get(name, 3)
        if type(value) is not int or not low <= value <= high:
            return False
    if any(not plain(row.get(key, ""), n) for key, n in TEXT_LIMITS.items()):
        return False
    for key in ("claimTitle", "pullTitle"):
        title = row.get(key, "")
        if re.search(r"[{}]", re.sub(r"\{(?:file|count)\}", "", title)) or (key == "claimTitle" and title and "{file}" not in title):
            return False
    prefix, branch = row.get("branchPrefix", ""), row.get("targetBranch", "")
    if not isinstance(prefix, str) or prefix and not re.fullmatch(r"[a-z][a-z0-9-]{0,19}/", prefix):
        return False
    if not isinstance(branch, str) or branch and (not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_./-]{0,99}", branch)
                                                  or ".." in branch or "//" in branch or branch.endswith(("/", ".", ".lock"))):
        return False
    rules, paths = row.get("rules", []), row.get("doNotTouch", [])
    return (isinstance(rules, list) and len(rules) <= 10 and all(r and plain(r, 200) for r in rules)
            and isinstance(paths, list) and len(paths) <= 30
            and all(isinstance(p, str) and re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_.*+/ -]{0,119}", p)
                    and ".." not in p and "//" not in p for p in paths))


def partners(root: Path = ROOT) -> list[dict[str, str]]:
    """Teams whose public yes is on record and not paused: the same rule the app uses for its star."""
    games = {(item["id"], item["repo"].lower()): item for item in json.loads((root / "registry/projects.json").read_text(encoding="utf-8"))}
    policy = json.loads((root / "registry/launch.json").read_text(encoding="utf-8"))
    if (not isinstance(policy, dict) or policy.keys() != {"schema", "projects"} or type(policy["schema"]) is not int
            or policy["schema"] != 1 or not isinstance(policy["projects"], list) or not 1 <= len(policy["projects"]) <= 2000):
        return []
    unique = {}
    for row in policy["projects"]:
        if isinstance(row, dict) and isinstance(row.get("id"), str):
            unique[row["id"]] = None if row["id"] in unique else row
    found = []
    for rule in unique.values():
        if rule and promotable(rule):
            game = games.get((rule["id"], rule["repo"].lower()))
            if game:
                found.append({"game": game["game"], "console": game["console"], "repo": rule["repo"], "url": rule["consentUrl"]})
    return sorted(found, key=lambda item: item["game"].lower())


def teams_page(teams: list[dict[str, str]]) -> str:
    if teams:
        rows = "".join(f'<li><h2>★ {esc(team["game"])}</h2><p>{esc(team["console"])}, rebuilt by '
                       f'{link("https://github.com/" + team["repo"], team["repo"])}. {link(team["url"], "They said yes here")}.</p></li>'
                       for team in teams)
        body = f'<ul class="teams-list">{rows}</ul>'
    else:
        body = "<p>No team has said yes yet. The first one goes at the top of this page.</p>"
    return ('<div class="page"><header class="page-head"><h1>Teams that want your help</h1><p>These teams rebuild a game and '
            "said yes, in public, to checked work from DecompQuest users. The app lists them first, with a star.</p></header>"
            f'<div class="answers">{body}<section><h2>Is this your project?</h2><p>Add one small file to your repository and you are on this '
            'page. You set the limits, and deleting the file stops everything. <a href="add.html">Add your project</a></p></section></div></div>')


def markdown_text(text: str) -> str:
    # Character references render literally without creating markup, mentions or autolinks.
    return "".join(c if c.isalnum() or c == " " else f"&#{ord(c)};" for c in text)


def readme_teams(teams: list[dict[str, str]]) -> str:
    rows = []
    for team in teams:
        repo, url = team["repo"], team["url"]
        if not consent_link(repo, url):
            raise SiteError("Invalid team agreement link")
        url = quote(url, safe="/:#?=%+-_&").replace("&", "&amp;")
        rows.append(f"- ★ **{markdown_text(team['game'])}** ({markdown_text(team['console'])}): "
                    f"[{repo}](https://github.com/{repo}) ([they said yes here]({url}))")
    return "\n".join(rows) or "No team has said yes yet. [Be the first](https://decompquest.com/add.html)."


def update_readmes(root: Path = ROOT) -> None:
    block = readme_teams(partners(root))
    for path in (root / "README.md", root / LAUNCH_README.relative_to(ROOT)):
        text = path.read_text(encoding="utf-8")
        new, changed = re.subn(r"(<!-- teams:start -->\n).*?(\n<!-- teams:end -->)",
                               lambda found: found[1] + block + found[2], text, flags=re.S)
        if changed != 1 or text.count("<!-- teams:start -->") != 1 or text.count("<!-- teams:end -->") != 1:
            raise SiteError(f"{path} needs exactly one teams block")
        path.write_text(new, encoding="utf-8")


# ---------- how it is built ----------

def pull_url(repo: str, number: int, tail: str = "") -> str:
    return f"https://github.com/{repo}/pull/{number}{tail}"


def comment_url(repo: str, url: str | None) -> str | None:
    """Only links to this repository's own pages go on the site."""
    return url if url and url.startswith(f"https://github.com/{repo}/") else None


def written_text(change: dict[str, Any]) -> str:
    if change["written"] == "pipeline":
        return "Written by the maintainer agent"
    if change["written"] == "disclosed":
        return f"Says {change['tool']} wrote it or helped"
    return "Who wrote it: not recorded"


def merged_text(change: dict[str, Any]) -> str:
    if change["merged_by_controller"]:
        return "Merged by the agent controller"
    if change["hold"]:
        return "Held for a person"
    return "Who decided the merge: not recorded"


def wall(record: dict[str, Any]) -> str:
    squares = []
    for change in record["changes"]:
        kind = change["written"] or "unknown"
        held = " held" if change["hold"] else ""
        label = f"#{change['number']} {change['title']}. {written_text(change)}. {merged_text(change)}."
        squares.append(f'<li><a class="square {kind}{held}" href="{pull_url(record["repo"], change["number"])}" '
                       f'title="{esc(label)}" aria-label="{esc(label)}">{change["number"]}</a></li>')
    return f'<ol class="wall">{"".join(squares)}</ol>'


def facts(record: dict[str, Any]) -> list[tuple[str, str, str]]:
    """Question, answer and how we know. Every number is counted from the record."""
    changes, repo = record["changes"], record["repo"]
    owner = repo.split("/")[0]
    total = len(changes)
    pipeline = [change for change in changes if change["written"] == "pipeline"]
    disclosed = [change for change in changes if change["written"] == "disclosed"]
    silent = total - len(pipeline) - len(disclosed)
    reviewed = [change for change in changes if change["reviews"]]
    held = [change for change in changes if change["hold"]]
    by_controller = [change for change in changes if change["merged_by_controller"]]
    passed = [change for change in changes if change["checks"] == "SUCCESS"]
    linked = [change for change in changes if change["issue"]]
    working = record["working"]
    rows = []

    rows.append(("Say an AI wrote them, or helped", f"{len(pipeline) + len(disclosed)} of {total}",
                 "From each change's own description or commits."
                 + (f" The other {silent} do not say." if silent else "")))

    note = "The agent picks up an issue, writes the change and sends it in by itself."
    if working:
        back = sum(1 for item in working for review in item["reviews"] if review["result"] == "changes")
        names = ", ".join(link(pull_url(repo, item["number"]), f"#{item['number']}") for item in working)
        note += f" {len(working)} more {'is' if len(working) == 1 else 'are'} open now ({names})"
        note += f", and reviewing agents have sent work back {count(back, 'time')}." if back else "."
    rows.append(("Written by the maintainer agent, from an issue", f"{len(pipeline)} of {total}", note))

    rows.append(("Have reviews by AI agents on record", f"{len(reviewed)} of {total}",
                 "Counted from review comments. Early approvals left no comment, so they are missing from this count."))

    rows.append(("Passed the automatic checks", f"{len(passed)} of {total}",
                 "The result GitHub shows for the last version of each change."))

    if by_controller:
        rows.append(("Merged by the agent controller", f"{len(by_controller)} of {total}",
                     "Counted from the note the controller leaves after a merge, or from its own account."
                     + (f" The other {total - len(by_controller)} have neither, so the page does not claim them."
                        if total > len(by_controller) else "")))
    else:
        rows.append(("Merged by the agent controller", "Not recorded",
                     ("Every change was" if all(change["merged_by"] == owner for change in changes) else "Changes were")
                     + " merged from the owner's GitHub account, which the controller has shared. GitHub cannot show "
                     "which of the two did it. A separate account for the controller is planned."))

    rows.append(("Held for a person", f"{len(held)} of {total}",
                 "These carried a mark that stops the automation from merging them."
                 + (f" For the other {total - len(held) - sum(1 for c in by_controller if not c['hold'])}, nobody "
                    "recorded who decided." if total - len(held) - sum(1 for c in by_controller if not c["hold"]) else "")))

    if len(linked) >= ENOUGH_FOR_TYPICAL:
        middle = statistics.median((when(change["merged"]) - when(change["issue"]["opened"])).total_seconds()
                                   for change in linked)
        rows.append(("Typical time from issue to merge", duration(middle),
                     f"The middle value of the {len(linked)} changes that are linked to an issue."))
    else:
        rows.append(("Typical time from issue to merge", "Not enough data",
                     f"Only {count(len(linked), 'merged change is', 'merged changes are')} linked to an issue. This "
                     f"needs at least {ENOUGH_FOR_TYPICAL}." if linked else "No merged change is linked to an issue yet."))
    return rows


def ledger_entry(record: dict[str, Any], change: dict[str, Any]) -> str:
    repo, number = record["repo"], change["number"]
    links = []
    if change["issue"]:
        links.append(link(f"https://github.com/{repo}/issues/{change['issue']['number']}", f"Issue #{change['issue']['number']}"))
    links.append(link(pull_url(repo, number), f"Change #{number}"))
    for index, review in enumerate(change["reviews"], 1):
        url = comment_url(repo, review["url"])
        if url:
            links.append(link(url, "Agent review" + (f" {index}" if len(change["reviews"]) > 1 else "")))
    links.append(link(pull_url(repo, number, "/checks"), "Checks"))
    notes = [f"{written_text(change)}."]
    if not change["reviews"]:
        notes.append("Agent review: not recorded.")
    if change["hold"]:
        reasons = " ".join(change["hold"]["reasons"]) or "The reason is not recorded in a comment."
        url = comment_url(repo, change["hold"]["url"])
        notes.append(f"<strong>Held for a person.</strong> {esc(reasons)}" + (f" {link(url, 'Reason')}" if url else ""))
    else:
        notes.append(f"{merged_text(change)}.")
    if change["issue"]:
        took = (when(change["merged"]) - when(change["issue"]["opened"])).total_seconds()
        notes.append(f"Issue to merge: {duration(took)}.")
    return (f'<li class="entry{" held" if change["hold"] else ""}"><div class="entry-head"><h3>{esc(change["title"])}</h3>'
            f'<time datetime="{esc(change["merged"])}">{day(change["merged"])}</time></div>'
            f'<p>{" ".join(notes)}</p><p class="entry-links">{" ".join(links)}</p></li>')


def how_its_built(record: dict[str, Any]) -> str:
    changes = record["changes"]
    newest = list(reversed(changes))
    older = newest[LATEST:]
    rows = "".join(f"<tr><th scope=\"row\">{esc(question)}</th><td class=\"answer\">{esc(answer)}</td><td>{note}</td></tr>"
                   for question, answer, note in facts(record))
    stale = ""
    if record.get("stale_since"):
        stale = (f'<p class="stale">GitHub could not be read on {moment_text(record["stale_since"])}, so this is still the '
                 f'record from {moment_text(record["generated"])}.</p>')
    more = ""
    if older:
        more = (f'<details class="older"><summary>Show the {count(len(older), "older change")}</summary><ol class="ledger">'
                + "".join(ledger_entry(record, change) for change in older) + "</ol></details>")
    return fill((SITE / "how-its-built.html").read_text(encoding="utf-8"),
                total=count(len(changes), "change"), updated=moment_text(record["generated"]),
                updated_iso=esc(record["generated"]), stale=stale, wall=wall(record), facts=rows,
                latest="".join(ledger_entry(record, change) for change in newest[:LATEST]), older=more)


# ---------- the whole site ----------

def placeholders(root: Path = ROOT) -> list[str]:
    """Unfinished parts of the launch page, the launch README and the FAQ."""
    names = []
    for path in (root / "site/launch.html", root / "docs/launch/README.launch.md", root / "docs/FAQ.md"):
        names += [f"{path.relative_to(root)}: {name}" for name in PLACEHOLDER.findall(path.read_text(encoding="utf-8"))]
    return names


def launch_readme() -> str:
    """The launch README without its first comment, which only explains the file."""
    return re.sub(r"\A<!--.*?-->\n+", "", LAUNCH_README.read_text(encoding="utf-8"), flags=re.S)


def build(record: dict[str, Any], out: Path, mode: str, *, draft: bool = False) -> None:
    if mode not in MODES:
        raise SiteError(f"unknown mode: {mode}")
    missing = placeholders()
    if mode == "launch" and missing and not draft:
        raise SiteError("the launch site is not finished:\n- " + "\n- ".join(missing))
    if out.exists() and any(out.iterdir()):
        raise SiteError(f"{out} is not empty")
    out.mkdir(parents=True, exist_ok=True)
    shutil.copytree(SITE / "assets", out / "assets")
    shutil.copy(SITE / "style.css", out / "style.css")
    (out / ".nojekyll").write_text("", encoding="utf-8")
    (out / "record.json").write_text(json.dumps(record, indent=1, ensure_ascii=False) + "\n", encoding="utf-8")
    shell = (SITE / "shell.html").read_text(encoding="utf-8")
    banner = '  <p class="draft-banner">Draft. This release is not out yet.</p>' if draft and mode == "launch" else ""

    def page(path: str, title: str, description: str, content: str) -> None:
        (out / (path or "index.html")).write_text(fill(
            shell, title=esc(title), description=esc(description), path=path, banner=banner, content=content), encoding="utf-8")

    page("how-its-built.html", "How DecompQuest is built by AI agents",
         "What AI agents did, what was held for a person, and what nobody recorded. Counted from the public GitHub record.",
         how_its_built(record))
    page("faq.html", "DecompQuest questions and answers",
         "Is it legal, is my game uploaded, what does it cost, and will it use up my AI plan?",
         faq((ROOT / "docs/FAQ.md").read_text(encoding="utf-8")))
    page("terms.html", "DecompQuest terms",
         "What you agree to when you use DecompQuest: your AI account, your games and the work you send.",
         faq((ROOT / "docs/TERMS.md").read_text(encoding="utf-8"), "Terms", "Sections"))
    page("teams.html", "Game teams that want DecompQuest's help",
         "The teams that said yes, in public, to checked work from DecompQuest users.", teams_page(partners()))
    page("add.html", "Add your decomp project to DecompQuest",
         "For teams that rebuild a game's code: say yes to checked, AI-assisted pull requests, on your own terms, with one file in your repository.",
         (SITE / "add.html").read_text(encoding="utf-8"))
    page("team-file.html", "decompquest.json explained",
         "The file a game project keeps in its repository to accept DecompQuest work: every entry, how to stop, and what is checked.",
         faq((ROOT / "docs/team-file.md").read_text(encoding="utf-8"), "The team file", "Sections"))
    shutil.copy(SITE / "add.js", out / "add.js")
    shutil.copy(SITE / "decompquest.schema.json", out / "decompquest.schema.json")
    if mode == "launch":
        page("", "DecompQuest: put your leftover AI time to work",
             "A free app for Windows and Linux. Your AI helps rebuild the code of GameCube and Wii games, and every piece is checked against the original.",
             (SITE / "launch.html").read_text(encoding="utf-8"))
    else:
        shutil.copy(SITE / "index.html", out / "index.html")


def set_mode(mode: str) -> None:
    if mode == "launch":
        missing = placeholders()
        if missing:
            raise SiteError("not ready to launch, still missing:\n- " + "\n- ".join(missing))
        (ROOT / "README.md").write_text(launch_readme(), encoding="utf-8")
    config = json.loads(CONFIG.read_text(encoding="utf-8"))
    config["mode"] = mode
    CONFIG.write_text(json.dumps(config, indent=2) + "\n", encoding="utf-8")
    print(f"mode is now {mode}." + (" README.md is now the launch README." if mode == "launch"
                                    else " Restore the preview README from git."))


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--record", type=Path)
    parser.add_argument("--out", type=Path)
    parser.add_argument("--mode", choices=MODES, default=json.loads(CONFIG.read_text(encoding="utf-8"))["mode"])
    parser.add_argument("--draft", action="store_true", help="build the launch page with its gaps showing; never deploy this")
    parser.add_argument("--set-mode", choices=MODES)
    parser.add_argument("--readme", action="store_true", help="write the teams that said yes into both READMEs")
    args = parser.parse_args()
    if args.readme:
        update_readmes()
        return 0
    try:
        if args.set_mode:
            set_mode(args.set_mode)
            return 0
        if not args.record or not args.out:
            parser.error("--record and --out are required")
        build(json.loads(args.record.read_text(encoding="utf-8")), args.out, args.mode, draft=args.draft)
    except SiteError as error:
        print(f"Site not built: {error}")
        return 1
    print(f"Built the {args.mode} site in {args.out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
