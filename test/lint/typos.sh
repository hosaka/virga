#!/bin/sh -eu

echo "Checking for misspellings..."

# git ls-files --cached would also list files deleted but not yet staged
git grep -lz --untracked -I -e '' | xargs -0 typos --force-exclude
