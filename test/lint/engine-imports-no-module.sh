#!/bin/sh -eu

echo "Checking that the engine imports no module and no module imports cobra..."

# One line per package: its import path, then its imports, test imports left out.
IMPORTS=$(go list -f '{{.ImportPath}} {{join .Imports " "}}' ./...)

OUT=$(echo "${IMPORTS}" | awk '
    function module(pkg) { return pkg ~ /^hosaka\.cc\/virga\/(incusos|cluster|tofu|linstor|ovn)(\/|$)/ }
    function engine(pkg) { return !module(pkg) && pkg !~ /^hosaka\.cc\/virga\/(cmd\/virga|test)(\/|$)/ }
    {
        for (i = 2; i <= NF; i++) {
            if (engine($1) && module($i)) print "ERROR: " $1 " imports the module " $i
            if (module($1) && $i ~ /^github\.com\/spf13\/cobra(\/|$)/) print "ERROR: the module " $1 " imports " $i
        }
    }')

if [ -n "${OUT}" ]; then
    echo "${OUT}"
    exit 1
fi
