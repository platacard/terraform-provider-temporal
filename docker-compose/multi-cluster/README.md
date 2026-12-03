# Multi-cluster environment

Two Temporal clusters, `cluster-a` and `cluster-b`, that can be connected to
each other. Both have global namespaces enabled, the same failover version
increment (10) and shard count (4), and different initial failover versions
(1 and 2). The Temporal server requires all of that before it accepts a
remote cluster.

The `temporal_cluster` acceptance test needs this environment. The regular CI
job runs a single dev server, so the test skips itself there.

```sh
docker compose -f docker-compose/multi-cluster/docker-compose.yaml up -d

# The provider talks to cluster-a; cluster-a reaches cluster-b by its
# container name on the shared network.
TEMPORAL_REMOTE_CLUSTER_ADDRESS=cluster-b:7233 TF_ACC=1 \
  go test ./internal/provider -run TestAccClusterResource -v

docker compose -f docker-compose/multi-cluster/docker-compose.yaml down
```

If port 7233 is taken on your machine, publish cluster-a elsewhere and tell
the test where it is:

```sh
CLUSTER_A_PORT=17233 docker compose -f docker-compose/multi-cluster/docker-compose.yaml up -d
TEMPORAL_PORT=17233 TEMPORAL_REMOTE_CLUSTER_ADDRESS=cluster-b:7233 TF_ACC=1 \
  go test ./internal/provider -run TestAccClusterResource -v
```
