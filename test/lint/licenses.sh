#!/bin/sh -eu

echo "Checking the licenses of Go dependencies..."

# go-proto is Apache-2.0 by its file headers but ships no LICENSE file for go-licenses to find.
go-licenses check --disallowed_types=forbidden,unknown,restricted --ignore github.com/rootless-containers/proto/go-proto ./...
