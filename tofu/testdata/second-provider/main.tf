terraform {
  required_providers {
    incus = {
      source = "lxc/incus"
    }
  }
}

module "names" {
  source = "./names"
}

resource "incus_instance" "app" {
  name = module.names.app
}
