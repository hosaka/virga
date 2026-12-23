#!/bin/sh -eu

echo "Checking the examples..."

ROOT=$(git rev-parse --show-toplevel)

tofu fmt -check -diff -recursive "${ROOT}/examples"

for adapter in "${ROOT}"/examples/*/virga; do
    cd "${adapter}"
    go vet -tags virga ./...
    golangci-lint run --config "${ROOT}/.golangci.yml" --build-tags virga --timeout 5m
    go mod tidy -diff
done
