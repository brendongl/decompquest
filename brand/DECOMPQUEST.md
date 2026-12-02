# DecompQuest — approved Match identity

Concept 3: interlocking D/Q letterforms with two offset code fragments. The
production vectors follow the chosen silhouette; the wordmark is outlined
Space Grotesk Bold (the existing SIL OFL font), not generated lettering.

Use `decompquest-symbol.svg` at 48 px and above and `decompquest-small.svg` at
16–32 px. Horizontal and stacked lockups have light/dark variants. Transparent
symbol exports span 16–2048 px; app tiles are opaque and circular-mask-safe.
`favicon.ico` contains native Windows/browser sizes. The social image is 1200×630.

Mint #08DDB0, violet #A865F5, navy #121428, light type #FAF7F0, dark type #15151B.
Keep 20 master units clear space. Do not distort, rotate or rearrange the letters.
Use navy tiles for stronger contrast on light backgrounds; use black/white variants
for single-ink printing. No print-colour or trademark clearance is claimed.

Run `python3 brand/export.py` with CairoSVG, fonttools[woff], Brotli and Pillow;
then `go-winres make` inside `app/`. All inputs are checked-in drawings/fonts.
Legacy `spare-cycles-*` filenames are compatibility aliases to the NEW artwork.
The old README below is historical; this file is the current identity guide.
