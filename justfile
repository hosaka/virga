#!/usr/bin/env just --justfile

system_areas := "host env install layer cluster update adapter ci"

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
check: (onpath 'git') (onpath 'go') (onpath 'golangci-lint') (onpath 'typos') (onpath 'go-licenses') (onpath 'govulncheck') (onpath 'shellcheck') (onpath 'tofu')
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

[arg('args', help='Passed to go test, e.g. -run TestName')]
[doc('run the Go tests')]
test *args: (onpath 'go') (onpath 'tofu')
    go test -v {{ args }} ./...
    for m in examples/*/virga; do [ -d "$m" ] || continue; (cd "$m" && go test {{ args }} ./...) || exit; done

# Static, since the probe packs the test binary into its image.
[arg('args', help='An area, then what go test takes, e.g. cluster -run TestClusterBootstrap')]
[doc('run the system tests, all of them or one area (needs KVM, swtpm and the `virga` Incus remote)')]
[positional-arguments]
system *args: (onpath 'go')
    #!/usr/bin/env bash
    set -euo pipefail
    run=()
    if [ $# -gt 0 ] && [ "${1#-}" = "$1" ]; then
      case " {{ system_areas }} " in
        *" ${1// /,} "*) run=(-run "^Test(?i:$1)[A-Z]") ;;
        *) echo "no area $1, only: {{ system_areas }}" >&2; exit 2 ;;
      esac
      shift
    fi
    prev=
    for arg; do
      if [[ " {{ system_areas }} " == *" ${arg// /,} "* ]]; then
        echo "$arg is an area, and a run takes one, as its first word: just system <area> [go test's arguments]. For the tests of two: -run 'TestCluster|TestLayer'" >&2; exit 2
      fi
      if [[ $arg != -* && ! $prev =~ ^--?(test\.)?(run|skip|list|count|timeout)$ ]]; then
        echo "go test would take $arg for a package. Write a flag's value as -flag=value, -shuffle=on for one" >&2; exit 2
      fi
      prev=$arg
    done
    CGO_ENABLED=0 go test -tags system -count=1 -p 1 -timeout 150m -v "${run[@]}" "$@" ./test/system/...

# Its timeout is over the 120 minutes virga test gives a scenario, so the driver outlives one that hangs.
[arg('name', help='A directory under examples/, or all')]
[doc('run an example on a virtual cluster (needs what `just system` needs, and tofu)')]
example name: (onpath 'go') (onpath 'git') (onpath 'tofu')
    VIRGA_EXAMPLE={{ quote(name) }} go test -tags example -count=1 -timeout 150m -v ./test/example/...

[private]
@onpath tool:
    echo 'using {{ require(tool) }}' > /dev/null
