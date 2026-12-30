#!/usr/bin/env bash
# Rebuilds shell/fonts/inter-latin.woff2 (X2.font-repro). Run: scripts/subset-font.sh [--check]
#
# Upstream: Inter 4.001 by Rasmus Andersson (release v4.1, https://github.com/rsms/inter/releases/download/v4.1/Inter-4.1.zip, sha256
# 9883fdd4a49d4fb66bd8177ba6625ef9a64aa45899767dde3d36aa425756b11e; its InterVariable.ttf is sha256 4989b125924991b90d05b2d16e0e388c48f7d5bb8b30539bbf9c755278d0ccaf).
# Source used here: the npm package @fontsource-variable/inter 5.2.5 (Inter by Rasmus Andersson, SIL Open Font License 1.1; the licence text is
# shell/fonts/OFL.txt and stays next to the font), file files/inter-latin-wght-normal.woff2, the Latin subset of Inter Variable 4.001 as Fontsource builds it (48,444 B, sha256 below; the script refuses any other file).
# What the script does to it (what X2.shell-diet did by hand):
#   1. weight axis limited to 400..700 (the product uses 400 to 650; shell/shell.css @font-face declares "400 700"),
#   2. glyphs limited to the @font-face unicode-range in shell/shell.css (U+0000-00FF, U+0131, U+0152-0153, ...),
#   3. layout features kept: calt ccmp locl tnum kern mark mkmk (frac, pnum, dnom, numr dropped), no hinting, glyph names dropped.
# Result: about 28 KB (tests/unit/font.test.mjs checks the weight axis, the features, the name entries, the cmap and the size). With --check the script rebuilds into a temp dir and fails if the bytes differ from the committed file.
# Needs network (npm pack, pip) and python3 with venv. Pinned with hashes in scripts/subset-font.requirements.txt: fonttools 4.69.1, brotli 1.2.1.
set -euo pipefail
SRC_PKG="@fontsource-variable/inter@5.2.5"
SRC_SHA256="f052ee44c3728dfd23aba8a4567150bc314d23903026fbb6ad089422c2df56af"
root="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
python3 -m venv "$tmp/venv"
"$tmp/venv/bin/pip" -q --disable-pip-version-check install --require-hashes -r "$root/scripts/subset-font.requirements.txt"
(cd "$tmp" && npm pack "$SRC_PKG" >/dev/null 2>&1 && tar xzf ./*.tgz)
src="$tmp/package/files/inter-latin-wght-normal.woff2"
echo "$SRC_SHA256  $src" | sha256sum -c - >/dev/null || { echo "the source font is not the pinned one" >&2; exit 1; }
"$tmp/venv/bin/python" - "$src" "$tmp/inter-latin.woff2" <<'PY'
import sys
from fontTools.ttLib import TTFont
from fontTools.varLib import instancer
from fontTools import subset
src, dst = sys.argv[1:3]
f = instancer.instantiateVariableFont(TTFont(src), {"wght": (400, 700)})
f.save(dst + ".ttf")
# the @font-face unicode-range of shell/shell.css
cps = {0x131, 0x152, 0x153, 0x2BB, 0x2BC, 0x2C6, 0x2DA, 0x2DC, 0x304, 0x308, 0x329, 0xFEFF, 0xFFFD, 0x20AC, 0x2122, 0x2191, 0x2193, 0x2212, 0x2215}
cps |= set(range(0x0, 0x100)) | set(range(0x2000, 0x2070))
o = subset.Options()
o.flavor = "woff2"; o.layout_features = ["calt", "ccmp", "locl", "tnum", "kern", "mark", "mkmk"]; o.hinting = False
o.recalc_timestamp = False
o.notdef_outline = True
o.name_IDs = [0, 1, 2, 3, 4, 5, 6, 13, 14]  # copyright (0), version (5), licence text and URL (13, 14) stay in the file (R123-04)
o.glyph_names = False
o.drop_tables += ["STAT"]
s = subset.Subsetter(o); ft = TTFont(dst + ".ttf", recalcTimestamp=False); s.populate(unicodes=cps); s.subset(ft)
# a fixed head.modified (2026-12-30), so the same inputs give the same bytes and --check can compare them
ft["head"].modified = 3881441921
subset.save_font(ft, dst, o)
PY
if [ "${1:-}" = "--check" ]; then
  cmp "$tmp/inter-latin.woff2" "$root/shell/fonts/inter-latin.woff2" && echo "shell/fonts/inter-latin.woff2 matches the script"
else
  cp "$tmp/inter-latin.woff2" "$root/shell/fonts/inter-latin.woff2"; ls -l "$root/shell/fonts/inter-latin.woff2"
fi
