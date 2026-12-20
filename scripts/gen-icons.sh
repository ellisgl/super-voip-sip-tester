#!/usr/bin/env bash
# Render build/appicon.svg into every icon the packages need (needs inkscape and
# python3-pil). The results are committed: builds don't need either tool.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p build/windows build/darwin build/linux
inkscape build/appicon.svg -w 1024 -h 1024 -o build/appicon.png >/dev/null 2>&1
python3 - <<'PY'
from PIL import Image
im = Image.open("build/appicon.png").convert("RGBA")
im.resize((256, 256), Image.LANCZOS).save("cmd/svst/icon.png", optimize=True)
im.resize((512, 512), Image.LANCZOS).save("build/linux/svst.png", optimize=True)
im.save("build/windows/icon.ico", sizes=[(16, 16), (24, 24), (32, 32), (48, 48), (64, 64), (128, 128), (256, 256)])
im.save("build/darwin/icons.icns")
PY
echo "icons written"
