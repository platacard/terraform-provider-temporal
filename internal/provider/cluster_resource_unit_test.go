package provider

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"go.temporal.io/api/operatorservice/v1"
	"go.temporal.io/api/serviceerror"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// testLocalCluster is the name of the cluster the fake client is connected to.
const testLocalCluster = "active"

// fakeOperatorClient emulates the server's cluster metadata handling: an
// upsert is keyed by the name the remote at the given address reports.
type fakeOperatorClient struct {
	operatorservice.OperatorServiceClient

	// remotes maps a frontend address to the cluster name reachable there.
	remotes map[string]string
	// clusters holds the registered clusters by name, the local one included.
	clusters map[string]*operatorservice.ClusterMetadata
	pageSize int
	upserts  int
}

func newFakeOperatorClient(remotes map[string]string) *fakeOperatorClient {
	return &fakeOperatorClient{
		remotes: remotes,
		clusters: map[string]*operatorservice.ClusterMetadata{
			testLocalCluster: {ClusterName: testLocalCluster, Address: "127.0.0.1:7233", IsConnectionEnabled: true},
		},
		pageSize: 1,
	}
}

func (f *fakeOperatorClient) AddOrUpdateRemoteCluster(_ context.Context, req *operatorservice.AddOrUpdateRemoteClusterRequest, _ ...grpc.CallOption) (*operatorservice.AddOrUpdateRemoteClusterResponse, error) {
	f.upserts++
	name, ok := f.remotes[req.GetFrontendAddress()]
	if !ok {
		return nil, serviceerror.NewUnavailable("unable to connect to " + req.GetFrontendAddress())
	}
	f.clusters[name] = &operatorservice.ClusterMetadata{
		ClusterName:            name,
		ClusterId:              name + "-id",
		Address:                req.GetFrontendAddress(),
		HttpAddress:            name + ":7243",
		InitialFailoverVersion: int64(len(f.clusters) + 1),
		HistoryShardCount:      4,
		IsConnectionEnabled:    req.GetEnableRemoteClusterConnection(),
		IsReplicationEnabled:   req.GetEnableReplication(),
	}
	return &operatorservice.AddOrUpdateRemoteClusterResponse{}, nil
}

func (f *fakeOperatorClient) RemoveRemoteCluster(_ context.Context, req *operatorservice.RemoveRemoteClusterRequest, _ ...grpc.CallOption) (*operatorservice.RemoveRemoteClusterResponse, error) {
	if _, ok := f.clusters[req.GetClusterName()]; !ok {
		// Mimic what a raw gRPC connection returns.
		return nil, status.Error(codes.NotFound, "The cluster to be deleted cannot be found in clusters cache.")
	}
	delete(f.clusters, req.GetClusterName())
	return &operatorservice.RemoveRemoteClusterResponse{}, nil
}

func (f *fakeOperatorClient) ListClusters(_ context.Context, req *operatorservice.ListClustersRequest, _ ...grpc.CallOption) (*operatorservice.ListClustersResponse, error) {
	names := make([]string, 0, len(f.clusters))
	for n := range f.clusters {
		names = append(names, n)
	}
	sort.Strings(names)

	start := 0
	if len(req.GetNextPageToken()) > 0 {
		start, _ = strconv.Atoi(string(req.GetNextPageToken()))
	}
	end := min(start+f.pageSize, len(names))

	resp := &operatorservice.ListClustersResponse{}
	for _, n := range names[start:end] {
		resp.Clusters = append(resp.Clusters, f.clusters[n])
	}
	if end < len(names) {
		resp.NextPageToken = []byte(strconv.Itoa(end))
	}
	return resp, nil
}

func upsertReq(address string, connection bool) *operatorservice.AddOrUpdateRemoteClusterRequest {
	return &operatorservice.AddOrUpdateRemoteClusterRequest{FrontendAddress: address, EnableRemoteClusterConnection: connection}
}

func TestListAllClusters_Paginates(t *testing.T) {
	f := newFakeOperatorClient(map[string]string{"b:7233": "b", "c:7233": "c"})
	ctx := context.Background()
	for _, addr := range []string{"b:7233", "c:7233"} {
		if _, err := f.AddOrUpdateRemoteCluster(ctx, upsertReq(addr, true)); err != nil {
			t.Fatal(err)
		}
	}

	clusters, err := listAllClusters(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(clusters) != 3 {
		t.Fatalf("expected 3 clusters across pages, got %d", len(clusters))
	}
}

func TestAddRemoteCluster(t *testing.T) {
	f := newFakeOperatorClient(map[string]string{"b:7233": "standby"})

	cluster, err := addRemoteCluster(context.Background(), f, testLocalCluster, upsertReq("b:7233", true))
	if err != nil {
		t.Fatal(err)
	}
	if cluster.GetClusterName() != "standby" || !cluster.GetIsConnectionEnabled() {
		t.Errorf("unexpected cluster: %+v", cluster)
	}
}

func TestAddRemoteCluster_IgnoresLocalClusterAddress(t *testing.T) {
	// The local cluster is listed with the same address the user passes.
	// It must not be mistaken for the remote.
	f := newFakeOperatorClient(map[string]string{"127.0.0.1:7233": "standby"})

	cluster, err := addRemoteCluster(context.Background(), f, testLocalCluster, upsertReq("127.0.0.1:7233", true))
	if err != nil {
		t.Fatal(err)
	}
	if cluster.GetClusterName() != "standby" {
		t.Errorf("expected the remote cluster, got %q", cluster.GetClusterName())
	}
}

func TestAddRemoteCluster_AlreadyRegistered(t *testing.T) {
	f := newFakeOperatorClient(map[string]string{"b:7233": "standby"})
	ctx := context.Background()
	if _, err := f.AddOrUpdateRemoteCluster(ctx, upsertReq("b:7233", true)); err != nil {
		t.Fatal(err)
	}
	upserts := f.upserts

	_, err := addRemoteCluster(ctx, f, testLocalCluster, upsertReq("b:7233", false))
	var already *errClusterAlreadyRegistered
	if !errors.As(err, &already) || already.name != "standby" {
		t.Fatalf("expected errClusterAlreadyRegistered for standby, got %v", err)
	}
	if f.upserts != upserts {
		t.Error("an already registered cluster must not be updated by create")
	}
}

func TestAddRemoteCluster_Unreachable(t *testing.T) {
	f := newFakeOperatorClient(nil)
	if _, err := addRemoteCluster(context.Background(), f, testLocalCluster, upsertReq("nowhere:7233", true)); err == nil {
		t.Fatal("expected an error for an unreachable remote")
	}
}

func TestUpdateRemoteCluster_TogglesConnection(t *testing.T) {
	f := newFakeOperatorClient(map[string]string{"b:7233": "standby"})
	ctx := context.Background()
	if _, err := addRemoteCluster(ctx, f, testLocalCluster, upsertReq("b:7233", true)); err != nil {
		t.Fatal(err)
	}

	cluster, err := updateRemoteCluster(ctx, f, "standby", upsertReq("b:7233", false))
	if err != nil {
		t.Fatal(err)
	}
	if cluster.GetIsConnectionEnabled() {
		t.Error("expected the connection to be disabled")
	}
}

func TestUpdateRemoteCluster_AddressOfDifferentCluster(t *testing.T) {
	f := newFakeOperatorClient(map[string]string{"b:7233": "standby", "c:7233": "other"})
	ctx := context.Background()
	if _, err := addRemoteCluster(ctx, f, testLocalCluster, upsertReq("b:7233", true)); err != nil {
		t.Fatal(err)
	}

	_, err := updateRemoteCluster(ctx, f, "standby", upsertReq("c:7233", true))
	if err == nil || !strings.Contains(err.Error(), `belongs to cluster "other"`) {
		t.Fatalf("expected an error naming the other cluster, got %v", err)
	}
}

func TestRemoveRemoteCluster_NotFoundIsSuccess(t *testing.T) {
	f := newFakeOperatorClient(nil)
	if err := removeRemoteCluster(context.Background(), f, "gone"); err != nil {
		t.Fatalf("expected no error for a missing cluster, got %v", err)
	}
}

func TestApplyClusterMetadata_KeepsHTTPAddressInput(t *testing.T) {
	data := ClusterResourceModel{}
	data.FrontendHTTPAddress = types.StringValue("b:7243")
	applyClusterMetadata(&data, &operatorservice.ClusterMetadata{ClusterName: "standby", Address: "b:7233", HistoryShardCount: 4})

	if data.FrontendHTTPAddress.ValueString() != "b:7243" {
		t.Error("frontend_http_address must not be overwritten from the server")
	}
	if data.ClusterName.ValueString() != "standby" || data.HistoryShardCount.ValueInt64() != 4 {
		t.Errorf("unexpected model: %+v", data)
	}
}

// staleCacheClient returns NotFound from RemoveRemoteCluster for the first
// staleCalls calls while the cluster is still stored, as a server whose
// cluster cache lags behind the database does.
type staleCacheClient struct {
	*fakeOperatorClient
	staleCalls int
}

func (s *staleCacheClient) RemoveRemoteCluster(ctx context.Context, req *operatorservice.RemoveRemoteClusterRequest, opts ...grpc.CallOption) (*operatorservice.RemoveRemoteClusterResponse, error) {
	if s.staleCalls > 0 {
		s.staleCalls--
		return nil, status.Error(codes.NotFound, "The cluster to be deleted cannot be found in clusters cache.")
	}
	return s.fakeOperatorClient.RemoveRemoteCluster(ctx, req, opts...)
}

func shortenClusterRemoveRetry(t *testing.T, timeout time.Duration) {
	t.Helper()
	oldTimeout, oldInterval := clusterRemoveTimeout, clusterRemoveRetryInterval
	clusterRemoveTimeout, clusterRemoveRetryInterval = timeout, time.Millisecond
	t.Cleanup(func() { clusterRemoveTimeout, clusterRemoveRetryInterval = oldTimeout, oldInterval })
}

func TestRemoveRemoteCluster_RetriesStaleCache(t *testing.T) {
	shortenClusterRemoveRetry(t, time.Second)
	f := newFakeOperatorClient(map[string]string{"b:7233": "standby"})
	ctx := context.Background()
	if _, err := f.AddOrUpdateRemoteCluster(ctx, upsertReq("b:7233", true)); err != nil {
		t.Fatal(err)
	}

	if err := removeRemoteCluster(ctx, &staleCacheClient{fakeOperatorClient: f, staleCalls: 2}, "standby"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.clusters["standby"]; ok {
		t.Error("expected the cluster to be removed once the cache caught up")
	}
}

func TestRemoveRemoteCluster_StaleCacheTimesOut(t *testing.T) {
	shortenClusterRemoveRetry(t, 10*time.Millisecond)
	f := newFakeOperatorClient(map[string]string{"b:7233": "standby"})
	ctx := context.Background()
	if _, err := f.AddOrUpdateRemoteCluster(ctx, upsertReq("b:7233", true)); err != nil {
		t.Fatal(err)
	}

	err := removeRemoteCluster(ctx, &staleCacheClient{fakeOperatorClient: f, staleCalls: 1 << 30}, "standby")
	if err == nil || !strings.Contains(err.Error(), "still registered") {
		t.Fatalf("expected a still-registered error, got %v", err)
	}
}
