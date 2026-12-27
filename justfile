#!/usr/bin/env just --justfile

[doc('take in pull requests from GitHub')]
mod pr '.forgejo/pr.just'

[doc('run the unit tests, the system tests or an example')]
mod test 'test/test.just'

[doc('list recipes (default)')]
@help:
    just --list --no-aliases

[arg('args', help='Recipe to show')]
[doc('show how to call a recipe')]
[no-exit-message]
@usage +args:
    just --usage {{ args }}

[doc('install git hooks')]
init: (onpath 'prek')
    prek install

[doc('static analysis (formatting, linters and the style checks)')]
check: (onpath 'git') (onpath 'go') (onpath 'golangci-lint') (onpath 'typos') (onpath 'go-licenses') (onpath 'govulncheck') (onpath 'goreleaser') (onpath 'shellcheck') (onpath 'tofu')
    #!/usr/bin/env bash
    set -euo pipefail
    failed=()

    for script in test/lint/*.sh; do
      if ! "$script"; then failed+=("$script"); fi
    done

    if [ "${#failed[@]}" -ne 0 ]; then
      echo "failed: ${failed[*]}" >&2
      exit 1
    fi

[doc('format the Go and HCL code the way `just check` expects')]
fmt: (onpath 'golangci-lint') (onpath 'tofu')
    golangci-lint fmt
    tofu fmt -recursive examples

[doc("build the host's virga into dist/")]
build: (onpath 'go')
    CGO_ENABLED=0 go build -o dist/ ./cmd/virga

[private]
@onpath tool:
    echo 'using {{ require(tool) }}' > /dev/null
