package provider_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"go.temporal.io/api/operatorservice/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// remoteClusterAddressEnv names the frontend address of a second Temporal
// cluster, reachable from the cluster at 127.0.0.1:7233. Both clusters need
// global namespaces enabled; docker-compose/multi-cluster provides such a pair.
const remoteClusterAddressEnv = "TEMPORAL_REMOTE_CLUSTER_ADDRESS"

// clusterTestPort is the port of the local cluster. It defaults to 7233 and
// can be overridden with TEMPORAL_PORT when that port is taken.
func clusterTestPort() string {
	if p := os.Getenv("TEMPORAL_PORT"); p != "" {
		return p
	}
	return "7233"
}

func clusterConfig(address string, connection bool) string {
	return fmt.Sprintf(`
provider "temporal" {
  host     = "127.0.0.1"
  port     = %q
  insecure = true
}

resource "temporal_cluster" "remote" {
  frontend_address  = %q
  enable_connection = %t
}
`, clusterTestPort(), address, connection)
}

func TestAccClusterResource(t *testing.T) {
	address := os.Getenv(remoteClusterAddressEnv)
	if address == "" {
		t.Skipf("%s not set; a second cluster with global namespaces enabled is required", remoteClusterAddressEnv)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckClusterDestroy(address),
		Steps: []resource.TestStep{
			{
				Config: clusterConfig(address, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_cluster.remote", "frontend_address", address),
					resource.TestCheckResourceAttr("temporal_cluster.remote", "enable_connection", "true"),
					resource.TestCheckResourceAttr("temporal_cluster.remote", "enable_replication", "false"),
					resource.TestCheckResourceAttrSet("temporal_cluster.remote", "cluster_name"),
					resource.TestCheckResourceAttrSet("temporal_cluster.remote", "cluster_id"),
					resource.TestCheckResourceAttrSet("temporal_cluster.remote", "initial_failover_version"),
					resource.TestCheckResourceAttrSet("temporal_cluster.remote", "history_shard_count"),
				),
			},
			{
				Config:   clusterConfig(address, true),
				PlanOnly: true,
			},
			{
				Config: clusterConfig(address, false),
				Check:  resource.TestCheckResourceAttr("temporal_cluster.remote", "enable_connection", "false"),
			},
			{
				ResourceName:                         "temporal_cluster.remote",
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "cluster_name",
				ImportStateIdFunc:                    clusterNameFromState("temporal_cluster.remote"),
				ImportStateVerifyIgnore:              []string{"frontend_http_address"},
			},
		},
	})
}

func clusterNameFromState(name string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return "", fmt.Errorf("resource %s not found in state", name)
		}
		return rs.Primary.Attributes["cluster_name"], nil
	}
}

// testAccCheckClusterDestroy verifies that no remote cluster with the given
// frontend address is still registered.
func testAccCheckClusterDestroy(address string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		conn, err := grpc.NewClient("127.0.0.1:"+clusterTestPort(), grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		resp, err := operatorservice.NewOperatorServiceClient(conn).ListClusters(ctx, &operatorservice.ListClustersRequest{PageSize: 100})
		if err != nil {
			return err
		}
		for _, c := range resp.GetClusters() {
			if c.GetAddress() == address {
				return fmt.Errorf("remote cluster %q at %q still registered", c.GetClusterName(), address)
			}
		}
		return nil
	}
}
