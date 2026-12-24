#!/bin/sh -eu

echo "Checking the licenses of Go dependencies..."

# go-proto is Apache-2.0 by its file headers but ships no LICENSE file for go-licenses to find.
# eventsource's LICENCE is the Apache-2.0 notice without the license's text, which go-licenses doesn't take for one.
go-licenses check --disallowed_types=forbidden,unknown,restricted \
    --ignore github.com/rootless-containers/proto/go-proto \
    --ignore github.com/donovanhide/eventsource \
    ./...
