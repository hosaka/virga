#!/bin/sh -eu

echo "Checking shell scripts with shellcheck..."

# git ls-files --cached would also list files deleted but not yet staged
git grep -lz --untracked -I -e '' -- '*.sh' | xargs -0 shellcheck
