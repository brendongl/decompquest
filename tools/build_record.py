#!/usr/bin/env python3
"""Read the public GitHub record of how DecompQuest is built and write it as record.json.

Every value comes from something anyone can open on GitHub: branch names, labels, comments, commit trailers,
linked issues and check results. When GitHub does not record something, the value here is null and the page says
"not recorded". Nothing is estimated.

If GitHub cannot be read, the last published record is reused with its own date (--fallback-url). If that is not
available either, this exits with an error, so nothing is deployed and the previous page stays up.
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import re
import sys
import urllib.request
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[1]
REPO = "brendongl/decompquest"
SCHEMA = 1

# maintainer/controller.py refuses to merge a pull request that carries one of these.
STOP_LABELS = ("human-review-required", "no-auto-merge", "agent:blocked", "agent:failed")
AGENT_BRANCH = re.compile(r"agent/issue-(\d+)")
CONTROLLER_REVIEW = re.compile(
    r"\A(\d+|Two|Three) confined reviews ran against commit `([0-9a-f]{40})`\. Changes are required\.")
# Approvals and merges carry a marker on line two; maintainer/README.md, "Public record", describes it. Anywhere else
# in a comment it proves nothing, because the controller also quotes text that outsiders can influence.
CONTROLLER_RECORD = re.compile(
    r"\A(?:\d confined reviews ran against commit `[0-9a-f]{40}`\. (?:Approved|Accepted with open remarks)\.|"
    r"Merged by the agent controller at commit `[0-9a-f]{40}`\.)\r?\n"
    r"<!-- decompquest-record (\{[^\r\n]*\}) -->(?:\r?\n|\Z)")
SESSION_REVIEW = re.compile(r"\A## Exact-head (?:cross-)?review record\b")
HOLD_COMMENT = "Autonomous merge is disabled for this exact revision:"
WORDS = {"Two": 2, "Three": 3}

TOOL = r"(Claude|Codex)"
AI_TRAILER = re.compile(rf"(?im)^co-authored-by:\s*{TOOL}\b[^\n]*<[^>\n]*@(?:anthropic|openai)\.com>")
AI_SENTENCES = (
    re.compile(rf"Generated with \[{TOOL}"),
    re.compile(rf"(?i)\bAI[- ]assist(?:ed|ance)\b[^.\n]{{0,60}}?\b{TOOL}\b"),
    re.compile(rf"(?i)^(?:Prepared|Designed|Implemented|Built)\b[^.\n]{{0,60}}?\bwith {TOOL}\b", re.M),
    re.compile(rf"(?i)[.] (?:Prepared|Implemented|Built) with {TOOL}\b"),
)
HOLD_REASONS = (
    ("protected path", "It touches protected files, such as security, release or automation code."),
    ("new sensitive capability", "It adds something sensitive, such as network access or running commands."),
    ("binary or archive", "It contains a file a reviewer cannot read."),
    ("large change", "It is very large."),
    ("test", "It removes or shrinks tests."),
    ("rename", "It renames files."),
)

QUERY = """
query($owner: String!, $name: String!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequests(first: 20, after: $after, orderBy: {field: CREATED_AT, direction: ASC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        number title body state isCrossRepository headRefName headRefOid createdAt mergedAt
        author { login } mergedBy { login }
        labels(first: 50) { nodes { name } }
        comments(first: 100) { nodes { url body createdAt author { login } } }
        closingIssuesReferences(first: 10) { nodes { number createdAt repository { nameWithOwner } } }
        mergeCommit { message }
        commits(last: 50) { nodes { commit { oid message statusCheckRollup { state } } } }
        timelineItems(first: 100, itemTypes: [LABELED_EVENT, UNLABELED_EVENT]) {
          nodes {
            __typename
            ... on LabeledEvent { createdAt label { name } }
            ... on UnlabeledEvent { createdAt label { name } }
          }
        }
      }
    }
  }
}
"""


class RecordError(RuntimeError):
    pass


def when(value: str) -> dt.datetime:
    return dt.datetime.fromisoformat(value.replace("Z", "+00:00"))


def login(entry: dict[str, Any] | None) -> str:
    """GitHub writes an app's name as "name" in one API and "name[bot]" in the other."""
    return str((entry or {}).get("login") or "").removesuffix("[bot]")


def fetch(repo: str, token: str) -> list[dict[str, Any]]:
    owner, name = repo.split("/")
    pulls: list[dict[str, Any]] = []
    after = None
    while True:
        body = json.dumps({"query": QUERY, "variables": {"owner": owner, "name": name, "after": after}}).encode()
        request = urllib.request.Request("https://api.github.com/graphql", data=body, headers={
            "Authorization": f"Bearer {token}", "Content-Type": "application/json", "User-Agent": "decompquest-site"})
        with urllib.request.urlopen(request, timeout=60) as response:
            answer = json.load(response)
        if answer.get("errors"):  # GitHub can send half an answer together with errors: never publish that
            raise RecordError(str(answer["errors"][0].get("message", "unknown GitHub error")))
        page = answer["data"]["repository"]["pullRequests"]
        pulls.extend(page["nodes"])
        if not page["pageInfo"]["hasNextPage"]:
            return pulls
        after = page["pageInfo"]["endCursor"]


def ai_tool(pull: dict[str, Any]) -> str | None:
    """Which AI tool the pull request itself says wrote it or helped, in its text or its commits."""
    texts = [str((pull.get("mergeCommit") or {}).get("message") or "")]
    texts += [str(node["commit"].get("message") or "") for node in pull["commits"]["nodes"]]
    for text in texts:
        found = AI_TRAILER.search(text)
        if found:
            return found.group(1).capitalize()
    for pattern in AI_SENTENCES:
        # "## AI assistance" is a heading in some descriptions, with the sentence on the next line.
        found = pattern.search(str(pull.get("body") or ""))
        if found:
            return found.group(1).capitalize()
    return None


def labels_at_merge(pull: dict[str, Any]) -> set[str]:
    """Labels on the pull request when it was merged, plus any still there now, so removing one hides nothing."""
    current = {label["name"] for label in pull["labels"]["nodes"]}
    then: set[str] = set()
    for event in sorted(pull["timelineItems"]["nodes"], key=lambda item: item["createdAt"]):
        if when(event["createdAt"]) > when(pull["mergedAt"]):
            break
        (then.add if event["__typename"] == "LabeledEvent" else then.discard)(event["label"]["name"])
    return current | then


def controller_record(comment: dict[str, Any], pull: dict[str, Any], trusted: set[str]) -> dict[str, Any] | None:
    """What a controller comment records about this pull request, or None if it is not a genuine record.

    The author comes from GitHub, never from the comment: anyone can type a marker.
    """
    found = CONTROLLER_RECORD.match(str(comment.get("body") or ""))
    if not found or login(comment.get("author")) not in trusted:
        return None
    try:
        record = json.loads(found.group(1))
    except ValueError:
        return None
    if record.get("v") != 1 or record.get("pull") != pull["number"] or record.get("event") not in (
            "approved", "accepted", "merged"):
        return None
    if not all(re.fullmatch(r"[0-9a-f]{40}", str(record.get(key))) for key in ("head", "base")):
        return None
    if record["event"] != "merged":
        reviewers = record.get("reviewers")
        if not isinstance(reviewers, list) or not reviewers or not all(isinstance(entry, dict) for entry in reviewers):
            return None
        if (record["event"] == "approved") != all(entry.get("verdict") == "approve" for entry in reviewers):
            return None
    return record


def merged_by_controller(pull: dict[str, Any], trusted: set[str], maintainer: str) -> bool | None:
    """True when the controller's own account merged it, or the account that merged it left the controller's record
    for exactly the commit that was merged. Otherwise None: nobody recorded it."""
    merged_by = login(pull.get("mergedBy"))
    if maintainer and merged_by == maintainer:
        return True
    for comment in pull["comments"]["nodes"]:
        record = controller_record(comment, pull, trusted)
        if (record and record["event"] == "merged" and record["head"] == pull["headRefOid"]
                and login(comment.get("author")) == merged_by):
            return True
    return None


def reviews(pull: dict[str, Any], trusted: set[str]) -> list[dict[str, Any]]:
    found = []
    seen = set()
    for comment in pull["comments"]["nodes"]:
        if login(comment.get("author")) not in trusted:  # anyone can type these words in a comment
            continue
        text = str(comment.get("body") or "")
        controller = CONTROLLER_REVIEW.match(text)
        if controller:
            found.append({
                "by": "controller", "reviewers": WORDS.get(controller.group(1)) or int(controller.group(1)),
                "result": "changes",
                "sha": controller.group(2), "url": comment["url"], "at": comment["createdAt"]})
            continue
        record = controller_record(comment, pull, trusted)
        if record:
            key = (record["event"], record["head"], record["base"])
            if record["event"] != "merged" and key not in seen:
                seen.add(key)
                found.append({
                    "by": "controller", "reviewers": len(record["reviewers"]), "result": record["event"],
                    "sha": record["head"], "url": comment["url"], "at": comment["createdAt"]})
        elif SESSION_REVIEW.match(text):
            found.append({"by": "session", "reviewers": None, "result": None, "sha": None,
                          "url": comment["url"], "at": comment["createdAt"]})
    return found


def hold(pull: dict[str, Any], trusted: set[str]) -> dict[str, Any] | None:
    """Why the automation was not allowed to merge this, or None when it carried no stop label."""
    stops = sorted(labels_at_merge(pull) & set(STOP_LABELS))
    if not stops:
        return None
    notes = [comment for comment in pull["comments"]["nodes"]
             if login(comment.get("author")) in trusted and str(comment.get("body") or "").startswith(HOLD_COMMENT)]
    listed = "\n".join(str(note["body"]) for note in notes[-1:])
    reasons = [plain for key, plain in HOLD_REASONS if f"- {key}" in listed]
    if not reasons and "no-auto-merge" in stops:
        reasons = ["It was marked as one a person must merge."]
    return {"labels": stops, "reasons": reasons, "url": notes[-1]["url"] if notes else None}


def derive(pulls: list[dict[str, Any]], *, repo: str, maintainer: str, now: str) -> dict[str, Any]:
    owner = repo.split("/")[0]
    maintainer = maintainer.removesuffix("[bot]")
    trusted = {name for name in (owner, maintainer) if name}
    changes, working = [], []
    for pull in pulls:
        built = AGENT_BRANCH.fullmatch(str(pull["headRefName"]))
        # The controller pushes this branch in our own repository and labels it. A fork could copy only the name.
        pipeline = bool(built and pull["isCrossRepository"] is False and login(pull.get("author")) in trusted
                        and "agent:auto-merge" in {label["name"] for label in pull["labels"]["nodes"]})
        if pull["state"] == "OPEN" and pipeline:
            working.append({"number": pull["number"], "issue": int(built.group(1)), "opened": pull["createdAt"],
                            "reviews": reviews(pull, trusted)})
        if not pull.get("mergedAt"):
            continue
        issues = [issue for issue in pull["closingIssuesReferences"]["nodes"]
                  if issue["repository"]["nameWithOwner"].lower() == repo.lower()]
        issue = min(issues, key=lambda item: item["createdAt"]) if issues else None
        head = next((node["commit"] for node in pull["commits"]["nodes"]
                     if node["commit"]["oid"] == pull["headRefOid"]), None)
        tool = ai_tool(pull)
        merged_by = login(pull.get("mergedBy"))
        changes.append({
            "number": pull["number"],
            "title": pull["title"],
            "opened": pull["createdAt"],
            "merged": pull["mergedAt"],
            "written": "pipeline" if pipeline else ("disclosed" if tool else None),
            "tool": tool,
            "reviews": reviews(pull, trusted),
            "hold": hold(pull, trusted),
            "merged_by": merged_by or None,
            "merged_by_controller": merged_by_controller(pull, trusted, maintainer),
            "issue": {"number": issue["number"], "opened": issue["createdAt"]} if issue else None,
            "checks": ((head or {}).get("statusCheckRollup") or {}).get("state"),
        })
    changes.sort(key=lambda change: change["merged"])
    return {"schema": SCHEMA, "repo": repo, "generated": now, "stale_since": None,
            "changes": changes, "working": working}


def published(url: str, now: str) -> dict[str, Any]:
    with urllib.request.urlopen(urllib.request.Request(url, headers={"User-Agent": "decompquest-site"}),
                                timeout=60) as response:
        record = json.load(response)
    if record.get("schema") != SCHEMA or record.get("repo") != REPO or not record.get("changes"):
        raise RecordError("the published record is not usable")
    record["stale_since"] = record.get("stale_since") or now
    return record


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--fallback-url", default="")
    args = parser.parse_args()
    now = dt.datetime.now(dt.timezone.utc).replace(microsecond=0).isoformat()
    maintainer = json.loads((ROOT / "site/site.json").read_text(encoding="utf-8"))["maintainer_login"]
    try:
        token = os.environ.get("GITHUB_TOKEN", "")
        if not token:
            raise RecordError("GITHUB_TOKEN is not set")
        record = derive(fetch(REPO, token), repo=REPO, maintainer=maintainer, now=now)
        if not record["changes"]:
            raise RecordError("GitHub returned no merged changes")
    except (OSError, ValueError, KeyError, TypeError, RecordError) as error:
        print(f"Could not read the record from GitHub: {error}", file=sys.stderr)
        if not args.fallback_url:
            return 1
        try:
            record = published(args.fallback_url, now)
        except (OSError, ValueError, RecordError) as again:
            print(f"No earlier record either: {again}. Nothing is deployed; the previous page stays up.", file=sys.stderr)
            return 1
        print(f"Reusing the record from {record['generated']}.", file=sys.stderr)
    args.out.write_text(json.dumps(record, indent=1, ensure_ascii=False) + "\n", encoding="utf-8")
    print(f"{len(record['changes'])} merged changes, {len(record['working'])} agent changes open")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
