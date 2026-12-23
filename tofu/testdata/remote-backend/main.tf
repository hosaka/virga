# No name under .invalid resolves, so tofu can't reach this backend.
terraform {
  backend "http" {
    address = "https://state.invalid/remote-backend"
  }
}

resource "terraform_data" "app" {
  input = "app"
}
