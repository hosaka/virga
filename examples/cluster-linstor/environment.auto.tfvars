# What differs from one cluster to the next. Virga leaves this file out of a test and writes its own from the machines it made.
cluster = {
  remote  = "linstor"
  address = "https://192.0.2.11:8443"
}

members = ["node-1", "node-2", "node-3"]

linstor_controller = {
  address = "192.0.2.101"
  prefix  = 24
  gateway = "192.0.2.1"
}
