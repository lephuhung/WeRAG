#!/bin/sh
# Re-render public/og-image.png (the 1200x630 link-preview card) from og.html
# with headless Chromium. Needs internet for the Google Fonts it loads.
# Usage: CHROME=/path/to/chrome sh scripts/og-image/render.sh
set -eu
here=$(cd "$(dirname "$0")" && pwd)
chrome=${CHROME:-$(ls -d "$HOME"/.cache/ms-playwright/chromium_headless_shell-*/*/chrome-headless-shell 2>/dev/null | tail -1)}
"$chrome" --no-sandbox --hide-scrollbars --window-size=1200,630 --virtual-time-budget=8000 \
  --screenshot="$here/../../public/og-image.png" "file://$here/og.html"
