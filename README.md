# Virga

One tool that runs the routine operations on Incus/IncusOS and tests your cluster on a virtual copy.

## Install

```bash
go install hosaka.cc/virga/cmd/virga@latest
```

Virga needs the Go toolchain anyway, to build a repository's `virga/` directory, and `go install` puts the binary in `$GOBIN`, or in `$(go env GOPATH)/bin` when that isn't set.

On a machine without Go, download the newest release's binary. On Linux and x86_64:

```bash
curl -fL --create-dirs -o ~/.local/bin/virga https://code.hosaka.cc/hosaka/virga/releases/download/latest/bin.linux.virga.x86_64
chmod +x ~/.local/bin/virga
```

The other systems have a file of their own under the same link:

| System | Binary |
|---|---|
| Linux, x86_64 | `bin.linux.virga.x86_64` |
| Linux, aarch64 | `bin.linux.virga.aarch64` |
| macOS, x86_64 | `bin.macos.virga.x86_64` |
| macOS, aarch64 | `bin.macos.virga.aarch64` |

To check the download against the release's checksums, which is optional:

```bash
curl -fsSL https://code.hosaka.cc/hosaka/virga/releases/download/latest/checksums.txt |
    sed -n "s|bin.linux.virga.x86_64|$HOME/.local/bin/virga|p" | sha256sum --check
```

On macOS the last command is `shasum -a 256 --check`. The macOS binaries are built and haven't been run yet.

## Versions

`virga --version` prints the version of Virga that runs. In a repository with a `virga/` directory that is the one `virga/go.mod` pins, whichever `virga` is installed. To move it to the newest:

```bash
cd virga
go get hosaka.cc/virga@latest
go mod tidy
```

Until the first major version, a new minor version may change the interface your own modules are written against. A new patch version only fixes.
