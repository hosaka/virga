terraform {
  required_version = ">= 1.13.0"

  required_providers {
    incus = {
      source  = "lxc/incus"
      version = "~> 1.2"
    }
  }
}

provider "incus" {
  default_remote = var.cluster.remote

  remote {
    name    = var.cluster.remote
    address = var.cluster.address
  }
}
