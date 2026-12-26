#!/bin/sh -eu

echo "Checking that nothing Virga prints names a file of its documentation..."

# A line that names one after // is a comment. No user runs what is under test/.
DOCS='\b(SPEC|README|TESTING|DESIGN|CONTRIBUTING)\b'
OUT=$(git grep --untracked -nP "^(?!.*//.*${DOCS}).*${DOCS}" -- '*.go' '*.tmpl' ':!*_test.go' ':!test/' || true)
if [ -n "${OUT}" ]; then
    echo "ERROR: a user of the binary doesn't have these files: ${OUT}"
    exit 1
fi
