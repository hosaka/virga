#!/usr/bin/env just --justfile

system_areas := "host env install layer cluster update adapter ci"

# The packages by the time they take, longest first. ci runs before them, any other that isn't here after them.
system_order := "update layer/rebuild cluster/remove cluster/rejoin layer/restore cluster/power install/node cluster/bootstrap adapter env/cli install/media env/create"

[doc('take in pull requests from GitHub')]
mod pr '.forgejo/pr.just'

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

[arg('args', help='Passed to go test, e.g. -run TestName')]
[doc('run the Go tests')]
test *args: (onpath 'go') (onpath 'tofu')
    go test -v {{ args }} ./...
    for m in examples/*/virga; do [ -d "$m" ] || continue; (cd "$m" && go test {{ args }} ./...) || exit; done

# Static, since the probe packs the test binary into its image.
[arg('args', help='Areas, then what go test takes, e.g. layer cluster -failfast')]
[doc('run the system tests, all of them or those of the areas (needs KVM, swtpm and the `virga` Incus remote)')]
[positional-arguments]
system *args: (onpath 'go')
    #!/usr/bin/env bash
    set -euo pipefail
    areas=()
    while [ $# -gt 0 ] && [ "${1#-}" = "$1" ]; do
      case " {{ system_areas }} " in
        *" ${1// /,} "*) areas+=("$1") ;;
        *) echo "no area $1, only: {{ system_areas }}" >&2; exit 2 ;;
      esac
      shift
    done
    # wants is a flag whose value has to be the next word.
    wants= failfast=
    for arg; do
      if [[ " {{ system_areas }} " == *" ${arg// /,} "* ]]; then
        echo "$arg is an area, and areas come first: just system <area>... [go test's arguments]" >&2; exit 2
      fi
      if [[ $wants && $arg == -* ]]; then break; fi
      if [[ $arg =~ ^(--|--?args)$ ]]; then
        echo "$arg hands what follows it to the tests themselves, which take no arguments. Leave it out" >&2; exit 2
      fi
      if [[ $arg != -* && ! $wants ]]; then
        echo "$arg is neither a flag nor a flag's value. Write a flag's value as -flag=value, -shuffle=on for one" >&2; exit 2
      fi
      wants=
      if [[ $arg =~ ^--?(test\.)?(run|skip|list|count|timeout)$ ]]; then wants=$arg; fi
      if [[ $arg =~ ^--?(test\.)?failfast(=(1|[tT]|true|TRUE|True))?$ ]]; then failfast=1; fi
    done
    if [[ $wants ]]; then
      echo "$wants has no value, give it one as the next word or as $wants=<value>" >&2; exit 2
    fi
    envs=${VIRGA_SYSTEM_ENVS:-1}
    if ! [[ $envs =~ ^[1-9][0-9]*$ ]]; then
      echo "VIRGA_SYSTEM_ENVS is $envs, want how many environments the tests use at once, 1 or more" >&2; exit 2
    fi
    if [ ${#areas[@]} -eq 0 ]; then areas=({{ system_areas }}); fi
    # go test starts packages in the order given, and one given twice once.
    packages=() ci=()
    for package in {{ system_order }}; do
      if [[ " ${areas[*]} " == *" ${package%%/*} "* ]]; then packages+=("./test/system/$package"); fi
    done
    for area in "${areas[@]}"; do
      if [ "$area" = ci ]; then ci=(./test/system/ci/...); else packages+=("./test/system/$area/..."); fi
    done
    tests() { CGO_ENABLED=0 go test -json -tags system -count=1 -p "$envs" -timeout 60m "$@"; }
    # The packages go first, since behind a flag go test doesn't know it takes none, and passes.
    {
      # go test catches an interrupt and exits 1, so bash alone would go on to the packages.
      trap 'exit 130' INT
      failed=0
      if [ ${#ci[@]} -gt 0 ]; then tests "${ci[@]}" "$@" || failed=1; fi
      if [[ $failed = 1 && $failfast ]]; then exit 1; fi
      if [ ${#packages[@]} -gt 0 ]; then tests "${packages[@]}" "$@" || failed=1; fi
      exit $failed
    } | go run ./test/ci log --events "${TMPDIR:-/tmp}/virga-system/events/$(date +%Y%m%d-%H%M%S)-$$.json"

# The driver bounds each example, so go test sets no timeout.
# exec has go test take the shell's place, so it gets the SIGTERM that just passes on.
[arg('name', help='A directory under examples/, or all')]
[doc('run an example on a virtual cluster (needs what `just system` needs, and tofu)')]
example name: (onpath 'go') (onpath 'git') (onpath 'tofu')
    exec env VIRGA_EXAMPLE={{ quote(name) }} go test -tags example -count=1 -timeout 0 -v -run '^TestExample$' ./test/example/...

[private]
@onpath tool:
    echo 'using {{ require(tool) }}' > /dev/null
