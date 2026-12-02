# Historical Spare Cycles logo kit

**Superseded:** use [DecompQuest identity guide](DECOMPQUEST.md). The files in this
folder now contain the approved DQ Match artwork, including legacy filename aliases.
The description below records the retired SC design, not the current files.

The approved SC data-fragment mark: a blue **S**, violet **C** and orange roof with
three departing blocks. The blocks represent small pieces of game code being
reconstructed and checked. This is an original mark inspired by geometric console
identities, not a Nintendo affiliation or trademark-clearance claim.

## Choose a file

- `spare-cycles-horizontal-color.svg`: light backgrounds and README headers.
- `spare-cycles-horizontal-dark.svg`: dark backgrounds, cream lettering.
- `spare-cycles-stacked-*.svg`: posters, larger square compositions.
- `spare-cycles-symbol.svg`: full three-fragment master, 48 px and larger.
- `spare-cycles-small.svg`: one enlarged fragment for 16–32 px; the letter gaps stay open.
- `spare-cycles-symbol-black.svg`, `-white.svg`, `-mono.svg`: single-ink applications.
- `spare-cycles-app-*.png`: opaque cream, circular-crop-safe launcher/PWA icons.
- `spare-cycles-symbol-*.png`: transparent exports from 16 to 2048 px.
- `favicon.ico`: Windows tray/browser multi-size icon, 16–256 px.

All final SVG lettering is outlined. The wordmark uses the project's existing
Space Grotesk Bold with tightened tracking (SIL OFL; license in
`webui/static/fonts/OFL-SpaceGrotesk.txt`). It is a production interpretation of
the selected concept, not a claim to reproduce the generated lettering exactly.

## Colour and spacing

| Colour | HEX | RGB | Approximate CMYK |
|---|---|---|---|
| Code blue | #0649CC | 6, 73, 204 | 97, 64, 0, 20 |
| Match violet | #7022E8 | 112, 34, 232 | 52, 85, 0, 9 |
| Fragment orange | #FF8000 | 255, 128, 0 | 0, 50, 100, 0 |
| Ink | #15151B | 21, 21, 27 | 22, 22, 0, 89 |
| Cream | #FAF7F0 | 250, 247, 240 | 0, 1, 4, 2 |

RGB masters are for screens. CMYK values are approximate, not press proofs;
no Pantone match is claimed. Request a physical proof for print production.

Keep at least one small fragment-width of empty space outside the drawing. Use
the horizontal wordmark at 180 px wide or larger; use symbol-only below that.
Full colour works best on cream or white. Use the cream launcher tile on very
dark backgrounds when the blue face needs more contrast. Use the white symbol
for a truly single-colour dark-background application.

Do not stretch, rotate, add shadows, change the three face colours, rearrange
the letter shapes or type a replacement wordmark. Preserve the approved
slightly asymmetric face angles rather than forcing a different cube shape.
The three-fragment master is deliberately more detailed than the favicon.

## Rebuild

Install CairoSVG, fonttools with WOFF support, Brotli and Pillow in an isolated
Python environment, then run `python3 brand/export.py` from the repository root.
The exporter uses only checked-in SVG geometry and the existing OFL font.
To regenerate native Windows resources, run `go-winres make` in `app/` using
the project's `app/winres/winres.json`. Go embeds those resources and the PWA
assets in subsequent builds; a running old binary must be replaced.

The PWA shell cache version must change whenever cached branding changes.
`go test ./webui` checks embedded assets, real PNG dimensions, offline cache
coverage and the maskable icon's safe circle.
