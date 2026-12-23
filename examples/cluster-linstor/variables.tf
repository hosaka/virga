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

variable "app_member" {
  description = "A cluster member the app runs on."
  type        = string
}

variable "linstor_controller" {
  description = "The LINSTOR controller's address on the members' LAN."
  type = object({
    address = string
    prefix  = number
    gateway = string
  })
}

variable "linstor_controller_member" {
  description = "Placement: the member the LINSTOR controller runs on. At bootstrap it is the founder."
  type        = string
}
