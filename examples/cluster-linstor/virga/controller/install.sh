#!/bin/sh
# Installs linstor-controller at the version given, from LINBIT's public repository. Safe to run again.
set -eu

version="$1"
list=/etc/apt/sources.list.d/linbit.list
export DEBIAN_FRONTEND=noninteractive

# apt gives dpkg's errors on stdout, and the step quotes stderr. Without a terminal dpkg leaves out its progress.
apt_install() { apt-get install -y -o Dpkg::Use-Pty=0 "$@" >&2; }

# Naming a package repairs one that is half installed. One that lacks a dependency takes --fix-broken first, which may remove packages.
install_packages() {
    apt-get install --simulate "$@" > /dev/null 2>&1 || apt_install --fix-broken --no-remove
    apt_install "$@"
}

# An interrupted run leaves its apt-get at work.
if pgrep -x apt-get > /dev/null; then
    echo "waiting for the apt-get that is already running" >&2
fi
while pgrep -x apt-get > /dev/null; do sleep 2; done

# A run that was cut short leaves packages to configure. What this can't, the installs below repair or report.
dpkg --configure -a || true

# Needed until the repository is set up, and apt refuses them while a package of LINSTOR's is broken.
if [ ! -e "$list" ]; then
    apt-get update
    install_packages ca-certificates curl gpg
fi
curl -fsSL https://packages.linbit.com/package-signing-pubkey.asc | gpg --dearmor --yes -o /usr/share/keyrings/linbit.gpg
echo "deb [signed-by=/usr/share/keyrings/linbit.gpg] http://packages.linbit.com/public trixie misc" | tee "$list" > /dev/null

# Without the flag a repository that can't be reached is a warning, and would read as one that lacks the version.
apt-get update --error-on=any

package=$(apt-cache madison linstor-controller | while read -r _ _ listed _; do
    case "$listed" in "$version"-*) echo "$listed"; break ;; esac
done)
if [ -z "$package" ]; then
    echo "packages.linbit.com has no linstor-controller $version" >&2
    exit 3
fi

# --fix-broken would take the newest version, and an apt upgrade later on too. LINSTOR's database doesn't go back from one.
printf 'Package: linstor-controller linstor-common\nPin: version %s-*\nPin-Priority: 900\n' "$version" | tee /etc/apt/preferences.d/linstor > /dev/null

# The controller depends on linstor-common of its own version, and apt would take the newest.
install_packages "linstor-controller=$package" "linstor-common=$package" linstor-client
systemctl enable --now linstor-controller
