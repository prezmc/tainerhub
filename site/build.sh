#!/bin/sh
# Assembles the tainerhub.dev site into one folder (default: _site).
# The pages live in site/; screenshots and the logo are copied from docs/
# so there's only one copy of each in the repo. Fails if the page refers
# to an image or guide that doesn't exist.
set -eu
cd "$(dirname "$0")/.."
out=${1:-_site}

rm -rf "$out"
mkdir -p "$out/images"
cp site/index.html site/style.css site/main.js site/CNAME "$out/"
cp docs/logo.svg "$out/logo.svg"

missing=0
for img in $(grep -o 'images/[A-Za-z0-9_.-]*' site/index.html | sort -u); do
  if [ -f "docs/$img" ]; then
    cp "docs/$img" "$out/$img"
  else
    echo "missing: docs/$img" >&2
    missing=1
  fi
done
for doc in $(grep -o 'blob/main/docs/[A-Za-z0-9_.-]*\.md' site/index.html | sed 's|blob/main/||' | sort -u); do
  [ -f "$doc" ] || { echo "missing: $doc" >&2; missing=1; }
done
[ "$missing" -eq 0 ]

touch "$out/.nojekyll"
echo "site built in $out ($(du -sh "$out" | cut -f1))"
