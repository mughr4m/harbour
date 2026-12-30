#!/bin/sh
# SPDX-FileCopyrightText: 2026 Ahmed Mughram
# SPDX-License-Identifier: GPL-3.0-only
#
# Checks a commit or pull request title against Conventional Commits 1.0.0.
set -eu
title=${1:-}
types='build|chore|ci|docs|feat|fix|perf|refactor|revert|style|test'

if ! printf '%s\n' "$title" | grep -Eq "^($types)(\([a-z0-9-]+\))?!?: [^ ].*$"; then
  echo "The title must look like 'fix(run): enforce the log size limit'." >&2
  echo "Allowed types: $(printf '%s' "$types" | tr '|' ' ')" >&2
  exit 1
fi
if [ "${#title}" -gt 100 ]; then
  echo "The title is longer than 100 characters." >&2
  exit 1
fi
echo "Title check passed."
