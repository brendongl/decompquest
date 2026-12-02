#!/usr/bin/env python3
"""Small dependency-free contract check for the public static site."""

from __future__ import annotations

from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import urlparse


ROOT = Path(__file__).resolve().parent


class PageParser(HTMLParser):
    def __init__(self) -> None:
        super().__init__()
        self.ids: set[str] = set()
        self.references: list[tuple[str, str]] = []
        self.external_scripts: list[str] = []
        self.title = ""
        self._in_title = False

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        values = dict(attrs)
        if values.get("id"):
            self.ids.add(values["id"] or "")
        for attr in ("href", "src"):
            value = values.get(attr)
            if value:
                self.references.append((tag, value))
        if tag == "script" and values.get("src", "").startswith(("http://", "https://")):
            self.external_scripts.append(values["src"] or "")
        if tag == "title":
            self._in_title = True

    def handle_endtag(self, tag: str) -> None:
        if tag == "title":
            self._in_title = False

    def handle_data(self, data: str) -> None:
        if self._in_title:
            self.title += data


def main() -> None:
    html_path = ROOT / "index.html"
    text = html_path.read_text(encoding="utf-8")
    parser = PageParser()
    parser.feed(text)

    assert 'https://brendongl.github.io/decompquest/' in text
    assert 'https://github.com/brendongl/decompquest' in text
    assert 'brendongl.github.io/spare-cycles' not in text
    assert 'github.com/brendongl/spare-cycles' not in text

    assert parser.title.strip() == "DecompQuest — leftover AI time for game preservation"
    assert {"main", "how", "preview", "roadmap", "questions"} <= parser.ids
    assert not parser.external_scripts, parser.external_scripts

    for phrase in (
        "Docker + Linux preview",
        "game decompilation (“decomp”)",
        "100% byte match",
        "does not open pull requests yet",
        "No invented dates",
        "Your game file stays on your computer",
    ):
        assert phrase in text, f"missing required plain-English claim: {phrase}"

    for tag, reference in parser.references:
        parsed = urlparse(reference)
        if parsed.scheme or parsed.netloc or reference.startswith(("#", "mailto:")):
            continue
        target = (ROOT / parsed.path).resolve()
        assert ROOT.resolve() in target.parents or target == ROOT.resolve(), f"path escapes site: {reference}"
        assert target.is_file(), f"missing local {tag} asset: {reference}"

    forbidden = ("google-analytics", "googletagmanager", "segment.com", "plausible.io")
    lowered = text.lower()
    assert not any(value in lowered for value in forbidden), "tracking code is not allowed"
    print("Static site contract passed")


if __name__ == "__main__":
    main()
