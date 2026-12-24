#!/bin/sh -eu

echo "Checking that every system test is named after an area..."

AREAS=$(sed -n 's/^system_areas := "\(.*\)"$/\1/p' justfile)
if [ -z "${AREAS}" ]; then
    echo "ERROR: justfile has no system_areas line."
    exit 1
fi

OUT=$(git grep --untracked -e '^func Test' -- ':(glob)test/system/*_test.go' | awk -v areas="${AREAS}" '
    BEGIN { n = split(areas, area, " ") }
    {
        file = substr($0, 1, index($0, ":") - 1)
        name = substr($0, index($0, ":func ") + 6)
        sub(/[^A-Za-z0-9_].*/, "", name)
        if (name == "TestMain") next
        for (i = 1; i <= n; i++) {
            len = length(area[i])
            if (substr(name, 1, 4) == "Test" && tolower(substr(name, 5, len)) == area[i] && substr(name, 5 + len, 1) ~ /^[A-Z]$/) next
        }
        print "ERROR: " file ": " name
    }
')

if [ -n "${OUT}" ]; then
    echo "${OUT}"
    echo "Name a system test Test<Area><What>, the areas are: ${AREAS}"
    exit 1
fi
