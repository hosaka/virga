# The state lives outside the repository. In a test Virga's override file puts a local backend in its place.
terraform {
  backend "http" {
    address = "https://state.example.test/cluster-basic"
  }
}
