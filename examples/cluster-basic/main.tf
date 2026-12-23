# The members' own LAN as a network of the cluster, made on each member and then for all.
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
      network = incus_network.uplink.name
    }
  }
}

resource "incus_instance" "app" {
  name     = "app"
  image    = "images:alpine/3.25"
  profiles = [incus_profile.app.name]
  target   = var.app_member

  config = {
    "environment.APP_TOKEN" = var.app_token
  }
}
