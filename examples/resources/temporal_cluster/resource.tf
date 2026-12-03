# Connect the cluster the provider points at to a remote cluster.
resource "temporal_cluster" "standby" {
  frontend_address   = "temporal-standby.example.internal:7233"
  enable_connection  = true
  enable_replication = true
}
