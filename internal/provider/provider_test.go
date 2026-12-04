package provider_test

import (
	"net"
	"testing"

	"github.com/platacard/terraform-provider-temporal/internal/provider"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	testAccTemporalHost = "127.0.0.1"
	testAccTemporalPort = "7233"

	providerConfig = `
provider "temporal" {
  host  = "` + testAccTemporalHost + `"
  port  = "` + testAccTemporalPort + `"
  insecure = true
}
`
)

func testAccTemporalConn(t *testing.T) *grpc.ClientConn {
	t.Helper()

	conn, err := grpc.NewClient(net.JoinHostPort(testAccTemporalHost, testAccTemporalPort), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Errorf("failed to close Temporal connection: %v", err)
		}
	})

	return conn
}

// testAccProtoV6ProviderFactories are used to instantiate a provider during
// acceptance testing. The factory function will be invoked for every Terraform
// CLI command executed to create a provider server to which the CLI can
// reattach.
var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"temporal": providerserver.NewProtocol6WithError(provider.New("test")()),
}
