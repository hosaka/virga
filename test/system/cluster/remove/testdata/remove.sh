#!/bin/sh -eu

# Removes the member Virga gives on stdin from the cluster by force, as an operator's script would.
member=$(sed -n 's/.*"member": *"\([^"]*\)".*/\1/p')
remote=$(incus remote get-default)

printf '{"message":"removing %s from %s for %s on a %s cluster"}\n' "$member" "$remote" "$VIRGA_OPERATION" "$VIRGA_TARGET"
incus cluster remove --force --yes "$remote:$member"
