variable "cluster" {
  description = "The cluster's remote in the Incus client configuration, and where its API answers."
  type = object({
    remote  = string
    address = string
  })
}

variable "members" {
  description = "Every cluster member, by name."
  type        = list(string)
}

variable "app_token" {
  description = "A secret the app reads from its environment."
  type        = string
  sensitive   = true
}

variable "lan" {
  description = "The members' LAN: its gateway, the length of its prefix, and the free addresses on it that OVN's routers take."
  type = object({
    gateway   = string
    prefix    = number
    ovn_range = string
  })
}

variable "ovn_central_addresses" {
  description = "The addresses of OVN's three centrals on the members' LAN, in the order of their names."
  type        = list(string)

  validation {
    condition     = length(var.ovn_central_addresses) == 3
    error_message = "OVN has three centrals here, so give three addresses."
  }
}

variable "ovn_central_1_member" {
  description = "The cluster member ovn-central-1 runs on. No other central runs there."
  type        = string
}

variable "ovn_central_2_member" {
  description = "The cluster member ovn-central-2 runs on. No other central runs there."
  type        = string
}

variable "ovn_central_3_member" {
  description = "The cluster member ovn-central-3 runs on. No other central runs there."
  type        = string
}

variable "web_member" {
  description = "A cluster member the app web runs on."
  type        = string
}

variable "db_member" {
  description = "A cluster member the app db runs on."
  type        = string
}
