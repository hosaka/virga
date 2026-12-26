# The cluster's own services: local storage, and the members' LAN without a network of the cluster,
# since the controller is made before the other members join.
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

# The controller's package comes from virga/controller, at the version the members' satellites run.
resource "incus_instance" "linstor_controller" {
  name     = "linstor-controller"
  image    = "images:debian/13/cloud"
  profiles = [incus_profile.infrastructure.name]
  target   = var.linstor_controller_member

  config = {
    "boot.autostart.priority" = "100"

    # An evacuation of its member moves the apps while it still runs, and stops it last.
    "cluster.evacuate" = "stop"

    "cloud-init.network-config" = yamlencode({
      version = 2
      ethernets = {
        eth0 = {
          addresses   = ["${var.linstor_controller.address}/${var.linstor_controller.prefix}"]
          nameservers = { addresses = [var.linstor_controller.gateway] }

          # Debian 13's cloud-init refuses "default" here, and the container then gets no address.
          routes = [{ to = "0.0.0.0/0", via = var.linstor_controller.gateway }]
        }
      }
    })
  }

  wait_for {
    type = "cloud-init"
  }
}

# Incus asks the controller for its version when this is set, and depends_on waits for the instance alone,
# so `virga cluster bootstrap` installs the controller's package before it applies this.
resource "incus_server" "linstor" {
  depends_on = [incus_instance.linstor_controller]

  config = {
    "storage.linstor.controller_connection" = "http://${var.linstor_controller.address}:3370"
  }
}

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
}

# The app's disk is on the pool the linstor module made at bootstrap.
resource "incus_profile" "app" {
  name = "app"

  device {
    name = "root"
    type = "disk"

    properties = {
      path = "/"
      pool = "remote"
    }
  }

  device {
    name = "eth0"
    type = "nic"

    properties = {
      network = incus_network.uplink.name
    }
  }
}

resource "incus_instance" "app" {
  depends_on = [incus_server.linstor]

  name     = "app"
  image    = "images:alpine/3.25"
  profiles = [incus_profile.app.name]
  target   = var.app_member

  config = {
    "environment.APP_TOKEN" = var.app_token
  }
}
