#!/bin/sh
# Installs linstor-controller at the version given, from LINBIT's public repository. Safe to run again.
set -eu

version="$1"
export DEBIAN_FRONTEND=noninteractive

# An interrupted run leaves its apt-get at work, and one whose node went down leaves packages half installed.
while pgrep -x apt-get > /dev/null; do sleep 2; done
dpkg --configure -a

apt-get update
apt-get install -y ca-certificates curl gpg
curl -fsSL https://packages.linbit.com/package-signing-pubkey.asc | gpg --dearmor --yes -o /usr/share/keyrings/linbit.gpg
echo "deb [signed-by=/usr/share/keyrings/linbit.gpg] http://packages.linbit.com/public trixie misc" > /etc/apt/sources.list.d/linbit.list

# Without the flag a repository that can't be reached is a warning, and would read as one that lacks the version.
apt-get update --error-on=any

package=$(apt-cache madison linstor-controller | awk -v v="$version" '$3 ~ "^" v "-" { print $3; exit }')
if [ -z "$package" ]; then
    echo "packages.linbit.com has no linstor-controller $version" >&2
    exit 3
fi

# The controller depends on linstor-common of its own version, and apt would take the newest.
apt-get install -y "linstor-controller=$package" "linstor-common=$package" linstor-client
systemctl enable --now linstor-controller
