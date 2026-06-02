#!/usr/bin/env bash
set -euo pipefail

index_file="web/marketplace/index.html"
app_js="web/marketplace/marketplace-app.js"
utility_js="web/marketplace/utility-ui.js"

test -f "$index_file"
test -f "$app_js"
test -f "$utility_js"

grep -q 'marketplace-app.js?v=' "$index_file"
if grep -q '^<script>$' "$index_file"; then
  echo "main marketplace app must be loaded from marketplace-app.js, not inline index.html script" >&2
  exit 1
fi

node --check "$utility_js"
node --check "$app_js"
