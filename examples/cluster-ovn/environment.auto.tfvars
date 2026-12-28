# What differs from one cluster to the next. Virga leaves this file out of a test and writes its own from the machines it made.
cluster = {
  remote  = "ovn"
  address = "https://192.0.2.11:8443"
}

members = ["node-1", "node-2", "node-3"]

lan = {
  gateway   = "192.0.2.1"
  prefix    = 24
  ovn_range = "192.0.2.111-192.0.2.120"
}

ovn_central_addresses = ["192.0.2.101", "192.0.2.102", "192.0.2.103"]
