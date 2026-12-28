#!/bin/sh
# Installs one of OVN's centrals from Zabbly's repository, and ends once it is up. Safe to run again, and one that works runs on as it is.
#   install.sh <series> <own address> <address to join, or ""> <northbound> <southbound>
# Without arguments it only says whether the central is up, by its exit code.
set -eu

export DEBIAN_FRONTEND=noninteractive

# standing is how a database stands by the central's own server of it, "cluster member, leader self" for one, or why that doesn't answer.
standing() {
    said=$(ovs-appctl --timeout=5 -t "/run/ovn/$1.ctl" cluster/status "$2" 2>&1) || { echo "$said"; return; }
    echo "$said" | while read -r key value; do
        case "$key" in
        Status:) printf '%s' "$value" ;;
        Leader:) printf ', leader %s' "$value" ;;
        esac
    done
}

# up holds once both databases are in their cluster and have a leader.
up() {
    for database in "ovnnb_db OVN_Northbound" "ovnsb_db OVN_Southbound"; do
        case "$(standing "${database% *}" "${database#* }")" in
        "cluster member, leader unknown") return 1 ;;
        "cluster member, leader "*) ;;
        *) return 1 ;;
        esac
    done
}

if [ $# -eq 0 ]; then
    up
    exit
fi

series="$1" own="$2" join="$3" northbound="$4" southbound="$5"
list=/etc/apt/sources.list.d/zabbly-ovn.list

# apt gives dpkg's errors on stdout, and the step quotes stderr. Without a terminal dpkg leaves out its progress.
apt_install() { apt-get install -y -o Dpkg::Use-Pty=0 -o Dpkg::Options::=--force-confold "$@" >&2; }

# The package starts the databases as it is installed, and one that is told of no other starts a cluster of its own.
options="--db-nb-cluster-local-addr=$own --db-sb-cluster-local-addr=$own"
if [ -n "$join" ]; then
    options="$options --db-nb-cluster-remote-addr=$join --db-sb-cluster-remote-addr=$join"
fi
options="$options --db-nb-create-insecure-remote=yes --db-sb-create-insecure-remote=yes"
options="$options --ovn-northd-nb-db=$northbound --ovn-northd-sb-db=$southbound"
echo "OVN_CTL_OPTS=\"$options\"" > /etc/default/ovn-central

# An interrupted run leaves its apt-get at work.
if pgrep -x apt-get > /dev/null; then
    echo "waiting for the apt-get that is already running" >&2
fi
while pgrep -x apt-get > /dev/null; do sleep 2; done

# "ii" is a package that is installed whole.
case "$(dpkg-query -W -f='${db:Status-Abbrev} ${Version}' ovn-central 2> /dev/null || true)" in
"ii "*"1:$series."*) ;;
*)
    # A run that was cut short leaves packages to configure. What this can't, the installs below repair or report.
    dpkg --configure -a || true

    # Needed until the repository is set up, and apt refuses them while a package of OVN's is broken.
    if [ ! -e "$list" ]; then
        apt-get update
        apt_install ca-certificates curl
    fi
    curl -fsSL https://pkgs.zabbly.com/key.asc -o /usr/share/keyrings/zabbly.asc
    echo "deb [signed-by=/usr/share/keyrings/zabbly.asc] https://pkgs.zabbly.com/ovn/stable trixie main" > "$list"

    # Without the flag a repository that can't be reached is a warning, and would read as one that lacks the series.
    apt-get update --error-on=any

    # The newest is listed first.
    package=$(apt-cache madison ovn-central | while read -r _ _ listed _; do
        case "$listed" in "1:$series."*) echo "$listed"; break ;; esac
    done)
    if [ -z "$package" ]; then
        echo "pkgs.zabbly.com has no OVN $series, the series the members run. Update the members first" >&2
        exit 3
    fi

    # ovn-northd may not be newer than the members' ovn-controller, so an apt upgrade stays in their series too. A run that ends before this keeps the pin it had.
    printf 'Package: ovn-central ovn-common\nPin: version 1:%s.*\nPin-Priority: 900\n' "$series" > /etc/apt/preferences.d/ovn

    # ovn-central doesn't depend on openvswitch-common, which has the database server and ovs-appctl.
    apt_install "ovn-central=$package" "ovn-common=$package" openvswitch-common
    ;;
esac

# Another central is touched only once this one is up.
tries=30
until up; do
    tries=$((tries - 1))
    if [ "$tries" -eq 0 ]; then
        echo "the databases aren't up within a minute, OVN_Northbound: $(standing ovnnb_db OVN_Northbound). OVN_Southbound: $(standing ovnsb_db OVN_Southbound)" >&2
        exit 4
    fi
    sleep 2
done
