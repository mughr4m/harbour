#!/bin/sh
# SPDX-FileCopyrightText: 2026 Ahmed Mughram
# SPDX-License-Identifier: GPL-3.0-only
#
# Fails if a tracked file should not be public. New Markdown files must be
# added to the list below on purpose.
set -eu
cd "$(git rev-parse --show-toplevel)"

is_private() {
  case "$1" in
    documents/*|.claude/*|*/.claude/*|.cursor/*|*/.cursor/*) return 0 ;;
    *.pdf|*.pem|*.key|*.sqlite|*.db|.env|*/.env) return 0 ;;
    readme.md|notice.md|contributing.md|security.md|support.md) return 1 ;;
    code_of_conduct.md|changelog.md|.github/pull_request_template.md) return 1 ;;
    docs/*claude*|docs/*agent*|docs/*audit*) return 0 ;;
    docs/*.md) return 1 ;;
    *.md|*.mdc|.cursorrules) return 0 ;;
  esac
  return 1
}

list=$(mktemp)
trap 'rm -f "$list"' EXIT
git ls-files > "$list"

found=0
while IFS= read -r file; do
  if is_private "$(printf '%s' "$file" | tr '[:upper:]' '[:lower:]')"; then
    echo "Must not be public: $file" >&2
    found=1
  fi
done < "$list"

[ "$found" -eq 0 ] || exit 1
echo "File check passed."
