#!/usr/bin/env python3
"""Dependency-free contract check for the public website, in both its preview and its launch form."""

from __future__ import annotations

import copy
import json
import re
import shutil
import sys
import tempfile
import unittest
from html import unescape
from html.parser import HTMLParser
from pathlib import Path
from unittest.mock import patch
from urllib.parse import urlparse

SITE = Path(__file__).resolve().parent
ROOT = SITE.parent
sys.path.insert(0, str(ROOT / "tools"))
import build_record  # noqa: E402
import build_site  # noqa: E402

HOME = "https://decompquest.com/"
SHA = "a" * 40
VOID = {"area", "br", "col", "hr", "img", "input", "link", "meta", "source", "track", "wbr"}


class PageParser(HTMLParser):
    def __init__(self) -> None:
        super().__init__()
        self.ids: list[str] = []
        self.references: list[tuple[str, str]] = []
        self.scripts = 0
        self.open: list[str] = []
        self.words: list[str] = []
        self.copy: list[str] = []
        self.markup: list[str] = []
        self.team_list = 0
        self.title = ""

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        values = dict(attrs)
        assert tag != "iframe", "embedded frame"
        if tag == "ul" and values.get("class") == "teams-list":
            self.team_list = len(self.open) + 1
        for name, value in attrs:
            # A GitHub project path is submitted data. Still check the actual
            # destination below, and inspect every resource and other attribute.
            if self.team_list and tag == "a" and name == "href" and value:
                assert value.startswith("https://github.com/"), value
            else:
                self.markup.append(f"{name}={value}")
        if values.get("id"):
            self.ids.append(values["id"] or "")
        for attr in ("href", "src", "poster"):
            if values.get(attr):
                self.references.append((tag, values[attr] or ""))
        self.scripts += tag == "script"
        assert not any(name.startswith("on") for name in values), f"inline script handler on <{tag}>"
        if tag == "img":
            assert "alt" in values, "image without alt text"
        if tag not in VOID:
            self.open.append(tag)

    def handle_endtag(self, tag: str) -> None:
        assert self.open and self.open[-1] == tag, f"</{tag}> closes {self.open[-1:]}"
        if len(self.open) == self.team_list:
            self.team_list = 0
        self.open.pop()

    def handle_data(self, data: str) -> None:
        self.words.append(data)
        # Preview claims and placeholders apply to authored copy. Only skip
        # plain team labels, never script/style contents or nested markup.
        if self.team_list:
            path = self.open[self.team_list:]
            if path == ["li", "h2"] and data.startswith("★ "):
                return
            if path == ["li", "p"] and data.endswith(", rebuilt by "):
                return
            if path == ["li", "p", "a"] and self.references[-1] == ("a", "https://github.com/" + data):
                return
        self.copy.append(data)
        if self.open and self.open[-1] == "title":
            self.title += data

    @property
    def text(self) -> str:
        return " ".join(" ".join(self.words).split())


def parse(path: Path) -> PageParser:
    parser = PageParser()
    parser.feed(path.read_text(encoding="utf-8"))
    assert not parser.open, f"{path.name}: unclosed {parser.open}"
    return parser


def pull(number: int, **changes: object) -> dict:
    """One pull request as GitHub's API returns it."""
    base = {
        "number": number, "title": f"Change {number}", "body": "", "state": "MERGED", "isCrossRepository": False,
        "headRefName": f"fix/{number}", "headRefOid": SHA, "createdAt": "2026-12-01T10:00:00Z",
        "mergedAt": f"2026-12-01T{10 + number % 12:02d}:30:00Z", "author": {"login": "brendongl"},
        "mergedBy": {"login": "brendongl"}, "labels": {"nodes": []}, "comments": {"nodes": []},
        "closingIssuesReferences": {"nodes": []}, "mergeCommit": {"message": "Change"},
        "commits": {"nodes": [{"commit": {"oid": SHA, "message": "Change", "statusCheckRollup": {"state": "SUCCESS"}}}]},
        "timelineItems": {"nodes": []},
    }
    return {**base, **changes}


def comment(body: str, who: str = "brendongl") -> dict:
    return {"url": "https://github.com/brendongl/decompquest/pull/1#issuecomment-1", "body": body,
            "createdAt": "2026-12-01T10:10:00Z", "author": {"login": who}}


def labels(*names: str) -> dict:
    return {"nodes": [{"name": name} for name in names]}


def issue(number: int, opened: str) -> dict:
    return {"nodes": [{"number": number, "createdAt": opened, "repository": {"nameWithOwner": "brendongl/decompquest"}}]}


def derive(*pulls: dict, maintainer: str = "") -> dict:
    return build_record.derive(list(pulls), repo="brendongl/decompquest", maintainer=maintainer, now="2026-12-25T06:00:00+00:00")


def answers(record: dict) -> dict[str, tuple[str, str]]:
    return {question: (answer, note) for question, answer, note in build_site.facts(record)}


def test_record() -> dict:
    """What the record says, and above all what it must not say."""
    changes_needed = f"3 confined reviews ran against commit `{SHA}`. Changes are required.\n\nReviewer 1: no."
    def marked(event: str, sentence: str, *verdicts: str, **changes: object) -> str:
        """A controller comment as maintainer/policy.py writes it."""
        data = {"v": 1, "event": event, "pull": 1, "head": SHA, "base": "b" * 40, "at": "2026-12-01T10:10:00+00:00"}
        if verdicts:
            data["reviewers"] = [{"role": "tests", "engine": "codex", "verdict": verdict} for verdict in verdicts]
        return f"{sentence}\n<!-- decompquest-record {json.dumps({**data, **changes}, separators=(',', ':'))} -->\n\nText"
    ran = f"3 confined reviews ran against commit `{SHA}`."
    approved = marked("approved", f"{ran} Approved.", *["approve"] * 3)
    merged = marked("merged", f"Merged by the agent controller at commit `{SHA}`.")
    held = "Autonomous merge is disabled for this exact revision:\n\n- protected path: AGENTS.md"
    pipeline = {"headRefName": "agent/issue-7", "labels": labels("automation", "agent:auto-merge")}

    # Nothing on GitHub about it means "not recorded", never a guess.
    plain = derive(pull(1))["changes"][0]
    assert (plain["written"], plain["hold"], plain["reviews"], plain["merged_by_controller"], plain["issue"]) == (
        None, None, [], None, None)

    # Talking about an AI is not the same as saying it wrote the change.
    def tool(body: str) -> str | None:
        return derive(pull(1, body=body))["changes"][0]["tool"]
    assert tool("Run several functions at once on Codex, safely.") is None
    assert tool("- [ ] No AI assistance\n- [ ] AI-assisted (name the harness/model and what it did below)") is None
    assert tool("AI-assisted: Codex made the documentation change.") == "Codex"
    assert tool("Generated with [Claude Code](https://claude.com/claude-code)") == "Claude"
    trailer = {"message": "x\n\nCo-authored-by: Claude Sonnet 5.6 <noreply@anthropic.com>"}
    assert derive(pull(1, mergeCommit=trailer))["changes"][0]["written"] == "disclosed"

    # Only the maintainer's own branch counts as its work, and only trusted accounts can write its comments.
    assert derive(pull(1, **pipeline))["changes"][0]["written"] == "pipeline"
    assert derive(pull(1, **pipeline, isCrossRepository=True))["changes"][0]["written"] is None
    assert derive(pull(1, headRefName="agent/issue-7"))["changes"][0]["written"] is None
    assert derive(pull(1, comments={"nodes": [comment(approved, "stranger")]}))["changes"][0]["reviews"] == []

    def first(*comments: dict, **changes: object) -> dict:
        return derive(pull(1, comments={"nodes": list(comments)}, **changes))["changes"][0]
    found = first(comment(approved), comment(approved))["reviews"]
    assert [(review["result"], review["reviewers"], review["sha"]) for review in found] == [("approved", 3, SHA)]
    # A round that went ahead with a reviewer's remarks open is never shown as approved.
    split = marked("accepted", f"{ran} Accepted with open remarks.", "approve", "request_changes", "approve")
    assert first(comment(split))["reviews"][0]["result"] == "accepted"
    # The marker counts only in its place, for this pull request, and when it agrees with itself.
    for fake in (f"{ran} Approved.", approved.splitlines()[1], f"{changes_needed}\n{approved}",
                 marked("approved", f"{ran} Approved.", "approve", pull=2),
                 marked("approved", f"{ran} Approved.", "approve", "request_changes"),
                 marked("approved", f"{ran} Approved."), marked("approved", f"{ran} Approved.", "approve", head="x")):
        assert not any(review["result"] == "approved" for review in first(comment(fake))["reviews"]), fake

    # A merge is the controller's when the account that merged left the record, for the commit that was merged.
    assert first(comment(merged))["merged_by_controller"] is True
    assert first(comment(merged))["reviews"] == []
    assert first(comment(merged, "stranger"))["merged_by_controller"] is None
    assert first(comment(merged), mergedBy={"login": "someone"})["merged_by_controller"] is None
    assert first(comment(merged), headRefOid="c" * 40)["merged_by_controller"] is None
    assert first(comment(approved))["merged_by_controller"] is None
    assert answers(derive(pull(1, comments={"nodes": [comment(merged)]}), pull(2)))[
        "Merged by the agent controller"][0] == "1 of 2"

    # A person's decision stays visible even if the label is taken off after the merge.
    removed = {"nodes": [
        {"__typename": "LabeledEvent", "createdAt": "2026-12-01T10:05:00Z", "label": {"name": "human-review-required"}},
        {"__typename": "UnlabeledEvent", "createdAt": "2026-12-02T10:05:00Z", "label": {"name": "human-review-required"}}]}
    assert derive(pull(1, timelineItems=removed))["changes"][0]["hold"]
    before = copy.deepcopy(removed)
    before["nodes"][1]["createdAt"] = "2026-12-01T10:06:00Z"
    assert derive(pull(1, timelineItems=before))["changes"][0]["hold"] is None

    # Without a record, the controller gets credit only for merges from its own account.
    assert answers(derive(pull(1)))["Merged by the agent controller"][0] == "Not recorded"
    bot = derive(pull(1), pull(2, mergedBy={"login": "dq-maintainer"}), maintainer="dq-maintainer[bot]")
    assert answers(bot)["Merged by the agent controller"][0] == "1 of 2"
    assert "nobody recorded who decided" in answers(bot)["Held for a person"][1]

    # Too few linked issues is not a typical time.
    few = [pull(n, closingIssuesReferences=issue(n, "2026-12-01T09:00:00Z")) for n in range(1, 5)]
    assert answers(derive(*few))["Typical time from issue to merge"][0] == "Not enough data"
    five = [pull(n, mergedAt=f"2026-12-01T{10 + n}:00:00Z", closingIssuesReferences=issue(n, "2026-12-01T10:00:00Z"))
            for n in range(1, 6)]
    assert answers(derive(*five))["Typical time from issue to merge"][0] == "3 hours"

    return derive(
        pull(1, title="<script>alert(1)</script> & more", body="AI-assisted: Codex made it.",
             comments={"nodes": [comment(changes_needed), comment(held)]}, labels=labels("human-review-required"),
             closingIssuesReferences=issue(9, "2026-12-01T09:00:00Z")),
        *[pull(number) for number in range(2, 14)],
        pull(14, **pipeline),
        pull(15, state="OPEN", mergedAt=None, comments={"nodes": [comment(changes_needed)]}, **pipeline))


def check_pages(out: Path) -> dict[str, PageParser]:
    pages = {path.name: parse(path) for path in out.glob("*.html")}
    assert set(pages) == {"index.html", "faq.html", "how-its-built.html", "terms.html", "add.html", "team-file.html", "teams.html"}
    for name, page in pages.items():
        raw = (out / name).read_text(encoding="utf-8")
        # Only the form for game projects may use a script, its own one, and it says how to do without.
        assert page.scripts == raw.count('<script src="add.js" defer></script>') == (name == "add.html"), f"{name}: the site must work without scripts"
        authored = " ".join(page.copy + page.markup) if name == "teams.html" else raw
        assert "{{" not in authored, f"{name}: unfilled template value"
        assert len(page.ids) == len(set(page.ids)), f"{name}: duplicate id"
        assert HOME in raw and "https://github.com/brendongl/decompquest" in raw
        assert "brendongl.github.io/spare-cycles" not in authored and "github.com/brendongl/spare-cycles" not in authored
        assert not any(word in authored.lower() for word in (
            "google-analytics", "googletagmanager", "segment.com", "plausible.io", "document.cookie"))
        for tag, reference in page.references:
            parsed = urlparse(reference)
            if parsed.scheme or parsed.netloc:
                assert parsed.scheme == "https", f"{name}: {reference}"
                assert tag in ("a", "link"), f"{name}: loads something from another site: {reference}"
                continue
            target = (out / parsed.path).resolve() if parsed.path else out / name
            assert out.resolve() in target.resolve().parents, f"path escapes site: {reference}"
            assert target.is_file(), f"{name}: missing {tag} target: {reference}"
            if parsed.fragment and target.suffix == ".html":
                assert parsed.fragment in pages[target.name].ids, f"{name}: no such place on the page: {reference}"
    return pages


def check_preview(out: Path) -> None:
    pages = check_pages(out)
    front = pages["index.html"]
    raw = (out / "index.html").read_text(encoding="utf-8")
    assert front.title.strip() == "DecompQuest — leftover AI time for game preservation"
    assert {"main", "how", "preview", "roadmap", "questions"} <= set(front.ids)
    for phrase in ("Docker + Linux preview", "game decompilation (“decomp”)", "100% byte match",
                   "does not open pull requests yet", "No invented dates", "Your game file stays on your computer"):
        assert phrase in raw, f"missing required plain-English claim: {phrase}"
    # Nothing that is not released yet may be advertised.
    for phrase in ("Download for Windows", "Try the demo", "one minute", "Demo recording"):
        for name, page in pages.items():
            copy_text = " ".join(" ".join(page.copy).split()) if name == "teams.html" else page.text
            assert phrase not in copy_text, f"{name} advertises the unreleased launch: {phrase}"


def check_teams(root: Path) -> None:
    """Only a public yes on the team's own repository, not paused, gets the star. The READMEs say the same."""
    yes = {"id": "a", "repo": "them/a", "consent": "agreed", "consentUrl": "https://github.com/them/a/issues/1"}
    rules = [yes, {**yes, "id": "b", "repo": "them/b", "consentUrl": "https://github.com/them/b/issues/2", "paused": True},
             {"id": "c", "repo": "them/c", "consent": "none"}, {**yes, "id": "d", "repo": "them/d"}]
    (root / "registry").mkdir(parents=True)
    (root / "registry/launch.json").write_text(json.dumps({"schema": 1, "projects": rules}), encoding="utf-8")
    (root / "registry/projects.json").write_text(json.dumps(
        [{"id": key, "repo": f"them/{key}", "game": f"<Game {key}>", "console": "Wii"} for key in "abcd"]), encoding="utf-8")
    teams = build_site.partners(root)
    assert [team["repo"] for team in teams] == ["them/a"], teams
    page = build_site.teams_page(teams)
    assert "★ &lt;Game a&gt;" in page and 'href="https://github.com/them/a/issues/1"' in page
    assert "No team has said yes yet" in build_site.teams_page([]) and "them/a" in build_site.readme_teams(teams)
    invalid = [
        {"consentUrl": "https://github.com/them/a/../../other/game/issues/1"},
        {"consentUrl": "https://github.com/them/a/%2e%2e/other/issues/1"},
        {"consentUrl": "https://user@github.com/them/a/issues/1"},
        {"paused": 0}, {"maxOpen": 11}, {"batch": 0}, {"rules": [""]}, {"claimTitle": "Missing file"},
        {"targetBranch": "../main"}, {"doNotTouch": ["../a"]}, {"unknown": True},
    ]
    for bad in [[yes, yes], [yes, {**yes, "consent": "none"}]] + [[{**yes, **change}] for change in invalid]:
        (root / "registry/launch.json").write_text(json.dumps({"schema": 1, "projects": bad}), encoding="utf-8")
        assert not build_site.partners(root), bad

    name = '![image](https://example.org/x) [link](file) **bold** <img src="x"> &amp;'
    (root / "registry/projects.json").write_text(json.dumps(
        [{"id": "a", "repo": "them/a", "game": name, "console": "<Wii>"}]), encoding="utf-8")
    (root / "registry/launch.json").write_text(json.dumps({"schema": 1, "projects": [yes]}), encoding="utf-8")
    copy_readmes(root)
    build_site.update_readmes(root)
    for block in readme_blocks(root):
        assert name in unescape(block) and "(<Wii>)" in unescape(block)
        assert block.count("](") == 2 and "![" not in block and "<" not in block and "**bold**" not in block
    try:
        build_site.readme_teams([{**teams[0], "url": "javascript:alert(1)"}])
    except build_site.SiteError:
        pass
    else:
        raise AssertionError("unsafe Markdown destination")


READMES = ("README.md", "docs/launch/README.launch.md")


def copy_readmes(root: Path) -> None:
    for path in READMES:
        (root / path).parent.mkdir(exist_ok=True, parents=True)
        shutil.copyfile(ROOT / path, root / path)


def readme_blocks(root: Path) -> list[str]:
    blocks = []
    for path in READMES:
        text = (root / path).read_text(encoding="utf-8")
        assert text.count("<!-- teams:start -->") == text.count("<!-- teams:end -->") == 1, path
        blocks.append(text.split("<!-- teams:start -->\n")[1].split("\n<!-- teams:end -->")[0])
    return blocks


def check_team_publication(root: Path) -> None:
    # A listing PR must leave both checked-in snapshots intact. Verify publication
    # on copies, then check the actual files in the separate README job.
    first, second = readme_blocks(ROOT)
    assert first and first == second, "the two README team sections disagree"
    copy_readmes(root)
    (root / "registry").mkdir()
    for path in ("registry/projects.json", "registry/launch.json"):
        shutil.copyfile(ROOT / path, root / path)
    build_site.update_readmes(root)
    expected = build_site.readme_teams(build_site.partners())
    assert readme_blocks(root) == [expected, expected]
    if "--published" in sys.argv:
        assert readme_blocks(ROOT) == [expected, expected], "run python3 tools/build_site.py --readme"


def check_launch(out: Path) -> None:
    pages = check_pages(out)
    front = pages["index.html"]
    assert {"main", "top", "demo", "need", "how", "open", "limits"} <= set(front.ids)
    for phrase in ("Put your leftover AI time to work", "Windows or Linux", "GameCube and Wii",
                   "no AI account and no internet", "answers were recorded earlier", "Windows protected your PC",
                   "There is no Mac download", "not affiliated with or endorsed by Anthropic, OpenAI"):
        assert phrase in front.text, f"missing launch claim: {phrase}"
    for phrase in ("Docker + Linux preview", "powered by", "Sign in with Claude", "free Claude"):
        assert phrase.lower() not in front.text.lower(), f"must not appear on the launch page: {phrase}"
    assert front.ids.index("demo") < front.ids.index("need"), "the demo comes first"


def check_record_page(out: Path) -> None:
    raw = (out / "how-its-built.html").read_text(encoding="utf-8")
    text = parse(out / "how-its-built.html").text
    assert "<script>alert" not in raw and "&lt;script&gt;" in raw, "titles from GitHub must be escaped"
    assert "14 changes" in text and "Not recorded" in text and "Held for a person" in text
    assert "Last read:" in text and "25 December 2026, 06:00 UTC" in text
    for phrase in ("Releases.", "Signing.", "Logins.", "A person signs and publishes it"):
        assert phrase in text, f"the page must say what stays with a person: {phrase}"
    assert len(json.loads((out / "record.json").read_text(encoding="utf-8"))["changes"]) == 14


def check_add_page(out: Path) -> None:
    raw, script = (out / "add.html").read_text(encoding="utf-8"), (out / "add.js").read_text(encoding="utf-8")
    assert "<noscript>" in raw and "team-file.html" in raw and "issues/new" in raw, "the page must work by hand too"
    for word in ("innerHTML", "insertAdjacentHTML", "document.write", "localStorage", "cookie", "eval("):
        assert word not in script, f"add.js must not use {word}"
    assert set(re.findall(r"https://[a-z][a-z.]+", script)) == {"https://api.decompquest.com", "https://github.com", "https://decompquest.com"}
    schema = json.loads((out / "decompquest.schema.json").read_text(encoding="utf-8"))
    sample = json.loads(re.search(r"(?s)<pre class=\"file-text\">(.*?)</pre>", raw)[1])
    assert set(schema["required"]) <= set(sample) <= set(schema["properties"]), "the example does not fit the schema"
    for name in schema["properties"]:
        assert name in script or name in ("paused", "pauseReason"), f"the form cannot fill in {name}"


def check_readmes(mode: str) -> None:
    readme = (ROOT / "README.md").read_text(encoding="utf-8")
    launch = build_site.launch_readme()
    if mode == "launch":
        assert readme == launch, "in launch mode README.md must be the launch README (tools/build_site.py --set-mode launch)"
    else:
        assert "Preview beta" in readme and readme != launch, "README.md must stay the preview README until launch"
    for name, text in (("README.md", readme), ("the launch README", launch), ("docs/FAQ.md", None)):
        base = ROOT / "docs" if text is None else ROOT
        text = text if text is not None else (ROOT / "docs/FAQ.md").read_text(encoding="utf-8")
        for target in re.findall(r"\]\(([^)#\s]+)[^)]*\)", text):
            if not re.match(r"[a-z]+:|\.\./\.\./", target):
                assert (base / target).exists(), f"{name}: broken link {target}"


def main() -> None:
    record = test_record()
    config = json.loads((SITE / "site.json").read_text(encoding="utf-8"))
    assert config["mode"] in build_site.MODES
    with tempfile.TemporaryDirectory() as temporary:
        root = Path(temporary)
        build_site.build(record, root / "preview", "preview")
        check_teams(root / "teams")
        check_team_publication(root / "publication")
        check_preview(root / "preview")
        check_record_page(root / "preview")
        check_add_page(root / "preview")
        build_site.build(record, root / "launch", "launch", draft=True)
        check_launch(root / "launch")
        check_record_page(root / "launch")
        missing = build_site.placeholders()
        if missing:
            assert config["mode"] == "preview", f"launch mode with unfinished parts: {missing}"
            try:
                build_site.build(record, root / "refused", "launch")
            except build_site.SiteError:
                pass
            else:
                raise AssertionError("an unfinished launch page must not build")
        build_site.build({**record, "stale_since": "2026-12-26T00:00:00Z"}, root / "stale", "preview")
        assert "GitHub could not be read on 26 December 2026" in parse(root / "stale/how-its-built.html").text
    check_readmes(config["mode"])
    print(f"Static site contract passed (live mode: {config['mode']}; "
          f"{len(missing)} launch placeholder(s) left)")


class SiteTest(unittest.TestCase):
    def test_site(self):
        main()

    def test_team_names_are_data_and_tracking_markup_is_rejected(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "registry").mkdir()
            repo = "them/google-analytics"
            url = f"https://github.com/{repo}/blob/main/decompquest.json"
            row = {"id": "project", "repo": repo}
            (root / "registry/launch.json").write_text(json.dumps({
                "schema": 1, "projects": [{**row, "consent": "agreed", "consentUrl": url}]}))
            title = "Try the demo {{document.cookie}} <iframe> segment.com"
            (root / "registry/projects.json").write_text(json.dumps([{**row, "game": title, "console": "Wii"}]))
            copy_readmes(root)
            build_site.update_readmes(root)
            for block in readme_blocks(root):
                self.assertIn(url, block)
                self.assertIn(title, unescape(block))
            out = root / "preview"
            with patch.object(build_site, "partners", return_value=build_site.partners(root)):
                build_site.build(test_record(), out, "preview")
            check_preview(out)
            page = out / "teams.html"
            raw = page.read_text()
            self.assertIn(title, parse(page).text)
            self.assertIn(f'href="{url}"', raw)
            self.assertIn("&lt;iframe&gt;", raw)
            for bad in ('<iframe></iframe>', '<script>document.cookie</script>',
                        '<link rel="stylesheet" href="https://google-analytics.com/x">',
                        '<style>body{background:url(https://plausible.io/x)}</style>',
                        '<p onclick="track()">x</p>', '<p>Try the demo</p>', '<p>{{missing}}</p>'):
                with self.subTest(bad=bad), self.assertRaises(AssertionError):
                    page.write_text(raw.replace("</li>", bad + "</li>", 1))
                    check_preview(out)


if __name__ == "__main__":
    # check_team_publication reads --published from sys.argv.
    unittest.main(argv=[sys.argv[0]])
