#!/usr/bin/env python3
"""Rebuild brand assets. Requires CairoSVG, fonttools[woff] and Pillow.

Only the two checked-in SVG drawings and the existing OFL Space Grotesk font
are sources. No network, AI service, personal paths or machine fonts are used.
Run from the repository root: python3 brand/export.py
"""
from pathlib import Path
import xml.etree.ElementTree as ET
import shutil

import cairosvg
from fontTools.ttLib import TTFont
from fontTools.varLib.instancer import instantiateVariableFont
from fontTools.pens.svgPathPen import SVGPathPen
from PIL import Image

ROOT = Path(__file__).resolve().parents[1]
BRAND = ROOT / "brand"
NS = "{http://www.w3.org/2000/svg}"


def drawing(name):
    root = ET.parse(BRAND / name).getroot()
    return "\n".join(f'<path fill-rule="evenodd" fill="{p.attrib["fill"]}" d="{p.attrib["d"]}"/>' for p in root.findall(NS + "path"))


def svg(name, box, content, title="DecompQuest"):
    path = BRAND / name
    path.write_text(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{box}" role="img" aria-label="{title}">\n<title>{title}</title>\n{content}\n</svg>\n')
    return path


def png(source, destination, size):
    cairosvg.svg2png(url=str(source), write_to=str(destination), output_width=size, output_height=size)


def main():
    mark = drawing("decompquest-symbol.svg")
    small = drawing("decompquest-small.svg")
    font = TTFont(ROOT / "webui/static/fonts/space-grotesk.woff2")
    if "fvar" in font:
        font = instantiateVariableFont(font, {"wght": 700})
    glyphs, cmap = font.getGlyphSet(), font.getBestCmap()
    paths, x = [], 0
    for char in "DecompQuest":
        name = cmap[ord(char)]
        pen = SVGPathPen(glyphs)
        glyphs[name].draw(pen)
        if pen.getCommands():
            paths.append(f'<path transform="translate({x} 0)" d="{pen.getCommands()}"/>')
        x += font["hmtx"][name][0] - (18 if char != " " else 0)
    # Outlined type: consistent optical tracking, no live font dependency.
    letters = "".join(paths)
    scale = 800 / x
    word = f'<g transform="translate(0 110) scale({scale} {-scale})">{letters}</g>'
    svg("spare-cycles-wordmark.svg", "-4 0 808 150", f'<g fill="#15151b">{word}</g>')
    for tone, ink in [("color", "#15151b"), ("dark", "#faf7f0")]:
        svg(f"spare-cycles-stacked-{tone}.svg", "0 0 900 980",
            f'<g transform="translate(150 40) scale(1.5)">{mark}</g>' + f'<g fill="{ink}" transform="translate(50 700)">{word}</g>')
        svg(f"spare-cycles-horizontal-{tone}.svg", "0 0 1110 256",
            f'<g transform="translate(12 22) scale(.55)">{mark}</g>' +
            f'<g fill="{ink}" transform="translate(280 52)">{word}</g>')
    for tone, ink in [("black", "#15151b"), ("white", "#ffffff"), ("mono", "#0649cc")]:
        root = ET.fromstring(f'<g>{mark}</g>')
        # One paint operation avoids antialias seams between same-colour faces.
        compound = " ".join(p.attrib["d"] for p in root)
        svg(f"spare-cycles-symbol-{tone}.svg", "-20 -20 440 400", f'<path fill-rule="evenodd" fill="{ink}" d="{compound}"/>')
    icon = svg("spare-cycles-app-icon.svg", "0 0 1024 1024",
        '<path fill="#121428" d="M0 0H1024V1024H0Z"/>' +
        f'<g transform="translate(232 264) scale(1.4)">{mark}</g>')
    # Keep old asset URLs working for cached clients and existing README links.
    shutil.copyfile(BRAND / "decompquest-symbol.svg", BRAND / "spare-cycles-symbol.svg")
    shutil.copyfile(BRAND / "decompquest-small.svg", BRAND / "spare-cycles-small.svg")
    for size in [16, 24, 32, 48, 64, 128, 180, 192, 256, 512, 1024, 2048]:
        source = BRAND / ("spare-cycles-small.svg" if size <= 32 else "spare-cycles-symbol.svg")
        png(source, BRAND / f"spare-cycles-symbol-{size}.png", size)
    for size in [180, 192, 512, 1024]:
        png(icon, BRAND / f"spare-cycles-app-{size}.png", size)
    social = svg("spare-cycles-social.svg", "0 0 1200 630",
        '<path fill="#121428" d="M0 0H1200V630H0Z"/>' +
        f'<g transform="translate(420 32) scale(.9)">{mark}</g>' +
        f'<g fill="#faf7f0" transform="translate(200 440)">{word}</g>')
    cairosvg.svg2png(url=str(social), write_to=str(ROOT / "site/assets/social-card.png"), output_width=1200, output_height=630)
    # ICO includes a dedicated simplified drawing at 16/24/32, full mark above.
    images = [Image.open(BRAND / f"spare-cycles-symbol-{size}.png") for size in [16, 24, 32, 48, 64, 128, 256]]
    images[-1].save(BRAND / "favicon.ico", format="ICO", sizes=[im.size for im in images], append_images=images[:-1])
    for folder in [ROOT / "webui/static", ROOT / "site/assets"]:
        shutil.copyfile(BRAND / "spare-cycles-small.svg", folder / "icon.svg")
        shutil.copyfile(BRAND / "spare-cycles-symbol.svg", folder / "logo.svg")
        for size in [192, 512]:
            shutil.copyfile(BRAND / f"spare-cycles-app-{size}.png", folder / f"icon-{size}.png")
        shutil.copyfile(BRAND / "spare-cycles-app-180.png", folder / "apple-touch-icon.png")
        shutil.copyfile(BRAND / "favicon.ico", folder / "favicon.ico")
    shutil.copyfile(BRAND / "spare-cycles-app-512.png", ROOT / "webui/static/icon-maskable-512.png")
    shutil.copyfile(BRAND / "spare-cycles-symbol-256.png", ROOT / "app/winres/icon.png")
    shutil.copyfile(BRAND / "favicon.ico", ROOT / "app/winres/icon.ico")
    for source in list(BRAND.glob("spare-cycles-*")):
        destination = BRAND / source.name.replace("spare-cycles-", "decompquest-")
        if destination.name not in {"decompquest-symbol.svg", "decompquest-small.svg"}:
            shutil.copyfile(source, destination)
    print("Exported brand kit and site/PWA/native icons")


if __name__ == "__main__":
    main()
