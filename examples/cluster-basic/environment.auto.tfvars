# What differs from one cluster to the next. Virga leaves this file out of a test and writes its own from the machines it made.
cluster = {
  remote  = "basic"
  address = "https://192.0.2.11:8443"
}

members = ["node-1", "node-2", "node-3"]

# Made up. A real one stays out of git.
app_token = "made-up-for-the-example"
