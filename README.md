# Virga

One tool that runs the routine operations on Incus/IncusOS and tests your cluster on a virtual copy.

## Install

Download the binary for your system from the [releases page](https://code.hosaka.cc/hosaka/virga/releases):

| System | Binary |
|---|---|
| Linux, x86_64 | `bin.linux.virga.x86_64` |
| Linux, aarch64 | `bin.linux.virga.aarch64` |
| macOS, x86_64 | `bin.macos.virga.x86_64` |
| macOS, aarch64 | `bin.macos.virga.aarch64` |

On Linux and x86_64, for `v0.1.0`:

```bash
curl -fLO https://code.hosaka.cc/hosaka/virga/releases/download/v0.1.0/bin.linux.virga.x86_64
curl -fLO https://code.hosaka.cc/hosaka/virga/releases/download/v0.1.0/checksums.txt
sha256sum --check --ignore-missing checksums.txt
mkdir -p ~/.local/bin
install -m 755 bin.linux.virga.x86_64 ~/.local/bin/virga
```

On macOS check it with `shasum -a 256 --check --ignore-missing checksums.txt`. The macOS binaries are built and haven't been run yet.

Or build it with Go:

```bash
go install hosaka.cc/virga/cmd/virga@latest
```

## Versions

`virga --version` prints the version of Virga that runs. In a repository with a `virga/` directory that is the one `virga/go.mod` pins, whichever `virga` is installed. To move it to another:

```bash
cd virga
go get hosaka.cc/virga@v0.1.0
go mod tidy
```

While the version starts with `v0`, each `v0.<n>.0` may change the interface your own modules are written against. A `v0.<n>.<p>` after it only fixes.
