package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"go.temporal.io/api/operatorservice/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	_ resource.Resource                = &ClusterResource{}
	_ resource.ResourceWithConfigure   = &ClusterResource{}
	_ resource.ResourceWithImportState = &ClusterResource{}
)

// listClustersPageSize is the page size used when listing clusters.
const listClustersPageSize = 100

// clusterRemoveTimeout bounds how long Delete waits for the server's cluster
// cache to catch up with a stored registration. The server refreshes the cache
// every minute by default. Variables so that tests can shorten them.
var (
	clusterRemoveTimeout       = 2 * time.Minute
	clusterRemoveRetryInterval = 5 * time.Second
)

// errClusterAlreadyRegistered is returned when a remote cluster with the
// requested frontend address is already known to the local cluster.
type errClusterAlreadyRegistered struct {
	name    string
	address string
}

func (e *errClusterAlreadyRegistered) Error() string {
	return fmt.Sprintf("remote cluster %q is already registered with frontend address %q; "+
		"import it with `terraform import <resource address> %s`", e.name, e.address, e.name)
}

// NewClusterResource creates a new instance of ClusterResource.
func NewClusterResource() resource.Resource {
	return &ClusterResource{}
}

// ClusterResource manages a remote cluster connection of the Temporal cluster
// the provider is configured against.
type ClusterResource struct {
	client grpc.ClientConnInterface
}

// ClusterResourceModel defines the data schema for a Temporal remote cluster resource.
type ClusterResourceModel struct {
	FrontendAddress        types.String `tfsdk:"frontend_address"`
	FrontendHTTPAddress    types.String `tfsdk:"frontend_http_address"`
	EnableConnection       types.Bool   `tfsdk:"enable_connection"`
	EnableReplication      types.Bool   `tfsdk:"enable_replication"`
	ClusterName            types.String `tfsdk:"cluster_name"`
	ClusterID              types.String `tfsdk:"cluster_id"`
	HTTPAddress            types.String `tfsdk:"http_address"`
	InitialFailoverVersion types.Int64  `tfsdk:"initial_failover_version"`
	HistoryShardCount      types.Int64  `tfsdk:"history_shard_count"`
}

// Metadata sets the resource type name.
func (r *ClusterResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cluster"
}

// Schema returns the schema for the Temporal remote cluster resource.
func (r *ClusterResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Temporal remote cluster connection. Registers a remote cluster with the cluster the provider " +
			"is connected to, and enables or disables the cross-cluster connection to it.\n\n" +
			"Both clusters must have global namespaces enabled, the same failover version increment, distinct initial " +
			"failover versions, and history shard counts that are multiples of each other. The cluster the provider " +
			"is connected to cannot be managed with this resource.",

		Attributes: map[string]schema.Attribute{
			"frontend_address": schema.StringAttribute{
				MarkdownDescription: "gRPC frontend address of the remote cluster, reachable from the local cluster (for example `cluster-b:7233`).",
				Required:            true,
			},
			"frontend_http_address": schema.StringAttribute{
				MarkdownDescription: "HTTP frontend address of the remote cluster. Sent to the server as is; current Temporal " +
					"servers ignore it and use the address the remote cluster reports, which is exposed as `http_address`.",
				Optional: true,
			},
			"enable_connection": schema.BoolAttribute{
				MarkdownDescription: "Whether the cross-cluster connection is enabled. Defaults to `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"enable_replication": schema.BoolAttribute{
				MarkdownDescription: "Whether replication streams to the remote cluster are active. Defaults to `false`. " +
					"Temporal servers that predate this setting ignore it and always report `false`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"cluster_name": schema.StringAttribute{
				MarkdownDescription: "Name of the remote cluster, as reported by the remote cluster itself. Used as the import ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"cluster_id": schema.StringAttribute{
				MarkdownDescription: "ID of the remote cluster.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"http_address": schema.StringAttribute{
				MarkdownDescription: "HTTP address of the remote cluster as stored by the server, if any.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"initial_failover_version": schema.Int64Attribute{
				MarkdownDescription: "Initial failover version of the remote cluster.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"history_shard_count": schema.Int64Attribute{
				MarkdownDescription: "History shard count of the remote cluster.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
		},
	}
}

// Configure sets up the resource with the provider's gRPC connection.
func (r *ClusterResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	// Prevent panic if the provider has not been configured yet
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(grpc.ClientConnInterface)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected grpc.ClientConnInterface, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.client = client
}

// Create registers the remote cluster.
func (r *ClusterResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ClusterResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	local, err := localClusterName(ctx, r.client)
	if err != nil {
		resp.Diagnostics.AddError("Client Error", "Unable to read local cluster info: "+err.Error())
		return
	}

	cluster, err := addRemoteCluster(ctx, operatorservice.NewOperatorServiceClient(r.client), local, upsertRequestFromModel(data))
	if err != nil {
		resp.Diagnostics.AddError("Request Error", "Unable to add remote cluster: "+err.Error())
		return
	}

	applyClusterMetadata(&data, cluster)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Info(ctx, "Added remote cluster", map[string]any{"cluster_name": cluster.GetClusterName()})
}

// Read refreshes the remote cluster state.
func (r *ClusterResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ClusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	clusters, err := listAllClusters(ctx, operatorservice.NewOperatorServiceClient(r.client))
	if err != nil {
		resp.Diagnostics.AddError("Client Error", "Unable to list clusters: "+err.Error())
		return
	}

	cluster := findClusterByName(clusters, state.ClusterName.ValueString())
	if cluster == nil {
		tflog.Info(ctx, "Remote cluster not found, removing from state", map[string]any{"cluster_name": state.ClusterName.ValueString()})
		resp.State.RemoveResource(ctx)
		return
	}

	applyClusterMetadata(&state, cluster)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update changes the frontend address or the connection and replication flags in place.
func (r *ClusterResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state ClusterResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	cluster, err := updateRemoteCluster(ctx, operatorservice.NewOperatorServiceClient(r.client), state.ClusterName.ValueString(), upsertRequestFromModel(plan))
	if err != nil {
		resp.Diagnostics.AddError("Request Error", "Unable to update remote cluster: "+err.Error())
		return
	}

	applyClusterMetadata(&plan, cluster)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes the remote cluster.
func (r *ClusterResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state ClusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := removeRemoteCluster(ctx, operatorservice.NewOperatorServiceClient(r.client), state.ClusterName.ValueString()); err != nil {
		resp.Diagnostics.AddError("Request Error", fmt.Sprintf(
			"Unable to remove remote cluster %q: %s\n\nNamespaces that replicate to this cluster must remove it from their cluster list first.",
			state.ClusterName.ValueString(), err))
		return
	}

	tflog.Info(ctx, "Removed remote cluster", map[string]any{"cluster_name": state.ClusterName.ValueString()})
}

// ImportState imports a registered remote cluster by its cluster name.
func (r *ClusterResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	local, err := localClusterName(ctx, r.client)
	if err != nil {
		resp.Diagnostics.AddError("Client Error", "Unable to read local cluster info: "+err.Error())
		return
	}
	if req.ID == local {
		resp.Diagnostics.AddError("Invalid Import ID", fmt.Sprintf("%q is the cluster the provider is connected to; only remote clusters can be managed.", req.ID))
		return
	}

	clusters, err := listAllClusters(ctx, operatorservice.NewOperatorServiceClient(r.client))
	if err != nil {
		resp.Diagnostics.AddError("Client Error", "Unable to list clusters: "+err.Error())
		return
	}

	cluster := findClusterByName(clusters, req.ID)
	if cluster == nil {
		resp.Diagnostics.AddError("Not Found", fmt.Sprintf("Remote cluster %q is not registered.", req.ID))
		return
	}

	data := ClusterResourceModel{FrontendHTTPAddress: types.StringNull()}
	applyClusterMetadata(&data, cluster)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// upsertRequestFromModel builds an AddOrUpdateRemoteCluster request from the desired state.
func upsertRequestFromModel(data ClusterResourceModel) *operatorservice.AddOrUpdateRemoteClusterRequest {
	return &operatorservice.AddOrUpdateRemoteClusterRequest{
		FrontendAddress:               data.FrontendAddress.ValueString(),
		FrontendHttpAddress:           data.FrontendHTTPAddress.ValueString(),
		EnableRemoteClusterConnection: data.EnableConnection.ValueBool(),
		EnableReplication:             data.EnableReplication.ValueBool(),
	}
}

// applyClusterMetadata copies the server-side view of a cluster into the model.
// frontend_http_address is left untouched because the server does not store it.
func applyClusterMetadata(data *ClusterResourceModel, cluster *operatorservice.ClusterMetadata) {
	data.FrontendAddress = types.StringValue(cluster.GetAddress())
	data.EnableConnection = types.BoolValue(cluster.GetIsConnectionEnabled())
	data.EnableReplication = types.BoolValue(cluster.GetIsReplicationEnabled())
	data.ClusterName = types.StringValue(cluster.GetClusterName())
	data.ClusterID = types.StringValue(cluster.GetClusterId())
	data.HTTPAddress = types.StringValue(cluster.GetHttpAddress())
	data.InitialFailoverVersion = types.Int64Value(cluster.GetInitialFailoverVersion())
	data.HistoryShardCount = types.Int64Value(int64(cluster.GetHistoryShardCount()))
}

// localClusterName returns the name of the cluster the provider is connected to.
func localClusterName(ctx context.Context, conn grpc.ClientConnInterface) (string, error) {
	info, err := workflowservice.NewWorkflowServiceClient(conn).GetClusterInfo(ctx, &workflowservice.GetClusterInfoRequest{})
	if err != nil {
		return "", err
	}
	return info.GetClusterName(), nil
}

// listAllClusters returns every cluster known to the local cluster, the local one included.
func listAllClusters(ctx context.Context, client operatorservice.OperatorServiceClient) ([]*operatorservice.ClusterMetadata, error) {
	var (
		clusters []*operatorservice.ClusterMetadata
		token    []byte
	)
	for {
		resp, err := client.ListClusters(ctx, &operatorservice.ListClustersRequest{
			PageSize:      listClustersPageSize,
			NextPageToken: token,
		})
		if err != nil {
			return nil, err
		}
		clusters = append(clusters, resp.GetClusters()...)
		token = resp.GetNextPageToken()
		if len(token) == 0 {
			return clusters, nil
		}
	}
}

// findClusterByName returns the cluster with the given name, or nil.
func findClusterByName(clusters []*operatorservice.ClusterMetadata, name string) *operatorservice.ClusterMetadata {
	for _, c := range clusters {
		if c.GetClusterName() == name {
			return c
		}
	}
	return nil
}

// findRemoteClusterByAddress returns the cluster other than the local one
// whose frontend address matches, or nil.
func findRemoteClusterByAddress(clusters []*operatorservice.ClusterMetadata, local, address string) *operatorservice.ClusterMetadata {
	for _, c := range clusters {
		if c.GetClusterName() != local && c.GetAddress() == address {
			return c
		}
	}
	return nil
}

// addRemoteCluster registers a new remote cluster and returns its metadata.
// It refuses to adopt a cluster that is already registered at the same address,
// because AddOrUpdateRemoteCluster would otherwise silently update it.
func addRemoteCluster(
	ctx context.Context,
	client operatorservice.OperatorServiceClient,
	local string,
	req *operatorservice.AddOrUpdateRemoteClusterRequest,
) (*operatorservice.ClusterMetadata, error) {
	clusters, err := listAllClusters(ctx, client)
	if err != nil {
		return nil, err
	}
	if existing := findRemoteClusterByAddress(clusters, local, req.GetFrontendAddress()); existing != nil {
		return nil, &errClusterAlreadyRegistered{name: existing.GetClusterName(), address: req.GetFrontendAddress()}
	}

	if _, err := client.AddOrUpdateRemoteCluster(ctx, req); err != nil {
		return nil, err
	}

	clusters, err = listAllClusters(ctx, client)
	if err != nil {
		return nil, err
	}
	cluster := findRemoteClusterByAddress(clusters, local, req.GetFrontendAddress())
	if cluster == nil {
		return nil, fmt.Errorf("remote cluster with frontend address %q was accepted by the server but is not listed", req.GetFrontendAddress())
	}
	return cluster, nil
}

// updateRemoteCluster re-registers the remote cluster with new settings. The
// server keys the registration by the name the remote cluster reports, so if
// the new frontend address points to a different cluster, that cluster is
// registered instead and an error is returned.
func updateRemoteCluster(
	ctx context.Context,
	client operatorservice.OperatorServiceClient,
	name string,
	req *operatorservice.AddOrUpdateRemoteClusterRequest,
) (*operatorservice.ClusterMetadata, error) {
	if _, err := client.AddOrUpdateRemoteCluster(ctx, req); err != nil {
		return nil, err
	}

	clusters, err := listAllClusters(ctx, client)
	if err != nil {
		return nil, err
	}
	cluster := findClusterByName(clusters, name)
	if cluster == nil {
		return nil, fmt.Errorf("remote cluster %q is no longer registered", name)
	}
	if cluster.GetAddress() != req.GetFrontendAddress() {
		other := findRemoteClusterByAddress(clusters, name, req.GetFrontendAddress())
		if other != nil {
			return nil, fmt.Errorf("frontend address %q belongs to cluster %q, not %q; the server registered %q as a separate remote cluster, "+
				"remove it with `temporal operator cluster remove --name %s` if that was not intended",
				req.GetFrontendAddress(), other.GetClusterName(), name, other.GetClusterName(), other.GetClusterName())
		}
		return nil, fmt.Errorf("remote cluster %q still has frontend address %q after the update", name, cluster.GetAddress())
	}
	return cluster, nil
}

// removeRemoteCluster removes the remote cluster. A cluster that is already
// gone is not an error.
//
// The server checks its in-memory cluster cache before deleting and returns
// NotFound when the cache has not yet picked up a registration that is already
// stored. ListClusters reads the stored list, so NotFound counts as success
// only once the cluster is no longer listed; until then the call is retried
// for up to clusterRemoveTimeout.
func removeRemoteCluster(ctx context.Context, client operatorservice.OperatorServiceClient, name string) error {
	deadline := time.Now().Add(clusterRemoveTimeout)
	for {
		_, err := client.RemoveRemoteCluster(ctx, &operatorservice.RemoveRemoteClusterRequest{ClusterName: name})
		// A raw gRPC connection returns status errors, not serviceerror types;
		// the status code covers both.
		if status.Code(err) != codes.NotFound {
			return err
		}

		clusters, listErr := listAllClusters(ctx, client)
		if listErr != nil {
			return listErr
		}
		if findClusterByName(clusters, name) == nil {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("cluster %q is still registered, but the server's cluster cache does not contain it yet (%w); "+
				"retry once the server has refreshed its cluster metadata", name, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(clusterRemoveRetryInterval):
		}
	}
}
