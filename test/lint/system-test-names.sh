#!/bin/sh -eu

echo "Checking that every system test is named after its directory's area..."

AREAS=$(sed -n 's/^system_areas := "\(.*\)"$/\1/p' test/test.just)
if [ -z "${AREAS}" ]; then
    echo "ERROR: test/test.just has no system_areas line."
    exit 1
fi

# Every Go file has a package line, so one without a test is looked at too.
OUT=$(git grep --untracked -e '^package ' -e '^func Test' -- 'test/system/*_test.go' | awk -v areas="${AREAS}" '
    BEGIN {
        n = split(areas, list, " ")
        for (i = 1; i <= n; i++) known[list[i]] = 1
    }
    {
        file = substr($0, 1, index($0, ":") - 1)
        split(file, part, "/")
        area = part[3]
        if (!(area in known)) {
            if (!(file in named)) print "ERROR: " file ": not in the directory of an area"
            named[file] = 1
            next
        }
        if (!match($0, /:func Test/)) next
        name = substr($0, RSTART + 6)
        sub(/[^A-Za-z0-9_].*/, "", name)
        if (name == "TestMain") next
        len = length(area)
        if (tolower(substr(name, 5, len)) == area && substr(name, 5 + len, 1) ~ /^[A-Z]$/) next
        print "ERROR: " file ": " name
    }
')

if [ -n "${OUT}" ]; then
    echo "${OUT}"
    echo "A system test is Test<Area><What> in test/system/<area>/, the areas are: ${AREAS}"
    exit 1
fi
