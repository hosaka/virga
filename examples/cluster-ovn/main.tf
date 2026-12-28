locals {
  # OVN's centrals by instance, one on each member, so that two are left while any member is down.
  ovn_centrals = {
    "ovn-central-1" = { address = var.ovn_central_addresses[0], member = var.ovn_central_1_member }
    "ovn-central-2" = { address = var.ovn_central_addresses[1], member = var.ovn_central_2_member }
    "ovn-central-3" = { address = var.ovn_central_addresses[2], member = var.ovn_central_3_member }
  }
}

# The cluster's own services: local storage, and the members' LAN without a network of the cluster,
# since OVN's centrals have to run before any OVN network does.
resource "incus_profile" "infrastructure" {
  name = "infrastructure"

  device {
    name = "root"
    type = "disk"

    properties = {
      path = "/"
      pool = "data"
    }
  }

  device {
    name = "eth0"
    type = "nic"

    properties = {
      nictype = "bridged"
      parent  = "uplink"
    }
  }
}

# OVN's databases and ovn-northd, which IncusOS doesn't run. Their packages come from virga/centrals, at the series the members run.
resource "incus_instance" "ovn_central" {
  for_each = local.ovn_centrals

  name     = each.key
  image    = "images:debian/13/cloud"
  profiles = [incus_profile.infrastructure.name]
  target   = each.value.member

  config = {
    "boot.autostart.priority" = "100"

    # It stays on its member in an evacuation, which moves the apps while it still runs and stops it last.
    "cluster.evacuate" = "stop"

    "cloud-init.network-config" = yamlencode({
      version = 2
      ethernets = {
        eth0 = {
          addresses   = ["${each.value.address}/${var.lan.prefix}"]
          nameservers = { addresses = [var.lan.gateway] }

          # Debian 13's cloud-init refuses "default" here, and the container then gets no address.
          routes = [{ to = "0.0.0.0/0", via = var.lan.gateway }]
        }
      }
    })
  }

  wait_for {
    type = "cloud-init"
  }
}

# Incus connects each member to its own Open vSwitch when this is set, which runs once the member's OVN service is on,
# and depends_on waits for the instances alone. So `virga centrals setup` installs OVN and switches the services on before it applies this.
resource "incus_server" "ovn" {
  depends_on = [incus_instance.ovn_central]

  config = {
    "network.ovn.northbound_connection" = join(",", [for address in var.ovn_central_addresses : "tcp:${address}:6641"])
  }
}

# The members' LAN as the uplink of the OVN networks, made on each member and then for all.
resource "incus_network" "uplink_member" {
  for_each = toset(var.members)

  name   = "uplink"
  type   = "physical"
  target = each.value

  config = {
    parent = "uplink"
  }
}

resource "incus_network" "uplink" {
  depends_on = [incus_network.uplink_member]

  name = "uplink"
  type = "physical"

  config = {
    "ipv4.gateway"    = "${var.lan.gateway}/${var.lan.prefix}"
    "ipv4.ovn.ranges" = var.lan.ovn_range
    "dns.nameservers" = var.lan.gateway
  }
}

# The apps' own network. It spans the members, and its router has an address of the LAN's for what leaves it.
resource "incus_network" "apps" {
  depends_on = [incus_server.ovn]

  name = "apps"
  type = "ovn"

  config = {
    network        = incus_network.uplink.name
    "ipv4.address" = "10.42.0.1/24"
    "ipv4.nat"     = "true"
    "ipv6.address" = "none"
  }
}

resource "incus_profile" "app" {
  name = "app"

  device {
    name = "root"
    type = "disk"

    properties = {
      path = "/"
      pool = "data"
    }
  }

  device {
    name = "eth0"
    type = "nic"

    properties = {
      network = incus_network.apps.name
    }
  }
}

resource "incus_instance" "web" {
  name     = "web"
  image    = "images:alpine/3.25"
  profiles = [incus_profile.app.name]
  target   = var.web_member

  config = {
    "environment.APP_TOKEN" = var.app_token
  }
}

resource "incus_instance" "db" {
  name     = "db"
  image    = "images:alpine/3.25"
  profiles = [incus_profile.app.name]
  target   = var.db_member
}
