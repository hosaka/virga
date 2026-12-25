#!/bin/sh -eu

echo "Checking the goreleaser configuration..."

if [ -z "$(git remote)" ]; then
    echo "Skipped: git has no remote here, and goreleaser check fails without one."
    exit 0
fi

goreleaser check
