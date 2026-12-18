#!/bin/sh -eu

echo "Checking the licenses of Go dependencies..."

go-licenses check --disallowed_types=forbidden,unknown,restricted ./...
