terraform {
  required_providers {
    incus = {
      source  = "lxc/incus"
      version = "1.2.1"
    }
  }
}

resource "incus_instance" "app" {
  name = "app"
}
