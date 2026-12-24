terraform {
  required_providers {
    random = {
      source = "hashicorp/random"
    }
  }
}

resource "random_pet" "app" {}

output "app" {
  value = random_pet.app.id
}
