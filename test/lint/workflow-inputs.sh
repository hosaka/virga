#!/bin/sh -eu

echo "Checking that no workflow input, variable or secret is written into a run line..."

# A run value is the rest of its line and every line after it that is indented deeper than its key.
OUT=$(git grep -l --untracked -I -e '' -- '.forgejo/*.yml' '.forgejo/*.yaml' | while IFS= read -r FILE; do
    awk '
        key && match($0, /[^ ]/) && RSTART <= key { key = 0 }
        !key && match($0, /^[ -]*run:/) { key = RLENGTH - 3 }
        key && /\$[{][{](([^}]|[}][^}])*[^A-Za-z0-9_-])?(inputs|vars|secrets|(github|forgejo)\.token)[^A-Za-z0-9_-]/ { print "ERROR: " FILENAME ":" FNR ": " $0 }
    ' "${FILE}"
done)

if [ -n "${OUT}" ]; then
    echo "${OUT}"
    echo "Pass the value through env: and read it as a shell variable."
    exit 1
fi
