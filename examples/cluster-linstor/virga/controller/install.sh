#!/bin/sh
# Installs linstor-controller at the version given, from LINBIT's public repository. Safe to run again.
set -eu

version="$1"
export DEBIAN_FRONTEND=noninteractive

# apt gives dpkg's errors on stdout, and the step quotes stderr. Without a terminal dpkg leaves out its progress.
apt_install() { apt-get install -y -o Dpkg::Use-Pty=0 "$@" >&2; }

# An interrupted run leaves its apt-get at work, and one whose node went down leaves packages half installed.
if pgrep -x apt-get > /dev/null; then
    echo "waiting for the apt-get that is already running" >&2
fi
while pgrep -x apt-get > /dev/null; do sleep 2; done
dpkg --configure -a

apt-get update
apt_install ca-certificates curl gpg
curl -fsSL https://packages.linbit.com/package-signing-pubkey.asc | gpg --dearmor --yes -o /usr/share/keyrings/linbit.gpg
echo "deb [signed-by=/usr/share/keyrings/linbit.gpg] http://packages.linbit.com/public trixie misc" | tee /etc/apt/sources.list.d/linbit.list > /dev/null

# Without the flag a repository that can't be reached is a warning, and would read as one that lacks the version.
apt-get update --error-on=any

package=$(apt-cache madison linstor-controller | while read -r _ _ listed _; do
    case "$listed" in "$version"-*) echo "$listed"; break ;; esac
done)
if [ -z "$package" ]; then
    echo "packages.linbit.com has no linstor-controller $version" >&2
    exit 3
fi

# The controller depends on linstor-common of its own version, and apt would take the newest.
apt_install "linstor-controller=$package" "linstor-common=$package" linstor-client
systemctl enable --now linstor-controller
