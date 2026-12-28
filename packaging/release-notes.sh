#!/bin/sh
# release-notes.sh v0.1.0: prints what CHANGELOG.md says about a version, and fails
# if it says nothing.
awk -v title="## $1" '
  $0 == title { found = 1; next }
  /^## /      { found = 0 }
  found       { print; if (NF) some = 1 }
  END         { exit !some }
' "$(dirname "$0")/../CHANGELOG.md" || {
  echo "CHANGELOG.md has no \"## $1\" section" >&2
  exit 1
}
