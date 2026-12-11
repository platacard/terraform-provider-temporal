package provider

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	commonv1 "go.temporal.io/api/common/v1"
	nexusv1 "go.temporal.io/api/nexus/v1"
	"go.temporal.io/api/operatorservice/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeNexusEndpointClient struct {
	operatorservice.OperatorServiceClient

	endpoints []*nexusv1.Endpoint
	requested []string
}

func (c *fakeNexusEndpointClient) GetNexusEndpoint(ctx context.Context, in *operatorservice.GetNexusEndpointRequest, opts ...grpc.CallOption) (*operatorservice.GetNexusEndpointResponse, error) {
	c.requested = append(c.requested, "get "+in.GetId())
	for _, endpoint := range c.endpoints {
		if strings.EqualFold(endpoint.GetId(), in.GetId()) {
			return &operatorservice.GetNexusEndpointResponse{Endpoint: &nexusv1.Endpoint{
				Id:        in.GetId(),
				Version:   endpoint.GetVersion(),
				Spec:      endpoint.GetSpec(),
				UrlPrefix: "/nexus/endpoints/" + in.GetId() + "/services",
			}}, nil
		}
	}

	return nil, status.Error(codes.NotFound, "not found")
}

func (c *fakeNexusEndpointClient) DeleteNexusEndpoint(ctx context.Context, in *operatorservice.DeleteNexusEndpointRequest, opts ...grpc.CallOption) (*operatorservice.DeleteNexusEndpointResponse, error) {
	c.requested = append(c.requested, "delete "+in.GetId())
	for _, endpoint := range c.endpoints {
		if endpoint.GetId() == in.GetId() {
			return &operatorservice.DeleteNexusEndpointResponse{}, nil
		}
	}

	return nil, status.Error(codes.NotFound, "error deleting nexus endpoint with ID: "+in.GetId())
}

func (c *fakeNexusEndpointClient) ListNexusEndpoints(ctx context.Context, in *operatorservice.ListNexusEndpointsRequest, opts ...grpc.CallOption) (*operatorservice.ListNexusEndpointsResponse, error) {
	c.requested = append(c.requested, "list "+in.GetName())
	resp := &operatorservice.ListNexusEndpointsResponse{}
	for _, endpoint := range c.endpoints {
		if in.GetName() == "" || endpoint.GetSpec().GetName() == in.GetName() {
			resp.Endpoints = append(resp.Endpoints, endpoint)
		}
	}

	return resp, nil
}

func testNexusEndpoint(id, name string) *nexusv1.Endpoint {
	return &nexusv1.Endpoint{
		Id:      id,
		Version: 1,
		Spec: &nexusv1.EndpointSpec{
			Name: name,
			Target: &nexusv1.EndpointTarget{Variant: &nexusv1.EndpointTarget_External_{
				External: &nexusv1.EndpointTarget_External{Url: "https://example.com/nexus"},
			}},
		},
	}
}

func testNexusEndpointState(t *testing.T, r *NexusEndpointResource, id string) tfsdk.State {
	t.Helper()

	schemaResp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, schemaResp)

	state := tfsdk.State{Schema: schemaResp.Schema}
	diags := state.Set(context.Background(), &NexusEndpointModel{
		Id:             types.StringValue(id),
		Name:           types.StringValue("endpoint"),
		Description:    types.StringNull(),
		ExternalTarget: &NexusEndpointExternalTargetModel{Url: types.StringValue("https://example.com/nexus")},
		Version:        types.Int64Value(1),
		UrlPrefix:      types.StringValue("/nexus/endpoints/" + id + "/services"),
	})
	if diags.HasError() {
		t.Fatalf("could not build the state: %v", diags)
	}

	return state
}

func TestNexusEndpointResource_StateIDInAnotherCase(t *testing.T) {
	const id = "0ac9f14a-3fb8-4526-90be-854c798f9582"
	ctx := context.Background()

	client := &fakeNexusEndpointClient{endpoints: []*nexusv1.Endpoint{testNexusEndpoint(id, "endpoint")}}
	r := &NexusEndpointResource{client: client}

	readResp := &resource.ReadResponse{State: testNexusEndpointState(t, r, strings.ToUpper(id))}
	r.Read(ctx, resource.ReadRequest{State: readResp.State}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	var refreshed NexusEndpointModel
	if diags := readResp.State.Get(ctx, &refreshed); diags.HasError() {
		t.Fatalf("read: %v", diags)
	}
	if refreshed.Id.ValueString() != id || refreshed.UrlPrefix.ValueString() != "/nexus/endpoints/"+id+"/services" {
		t.Errorf("read: got id %s and url_prefix %s, want the canonical ID", refreshed.Id, refreshed.UrlPrefix)
	}

	deleteResp := &resource.DeleteResponse{State: testNexusEndpointState(t, r, strings.ToUpper(id))}
	r.Delete(ctx, resource.DeleteRequest{State: deleteResp.State}, deleteResp)
	if deleteResp.Diagnostics.HasError() {
		t.Errorf("delete: %v", deleteResp.Diagnostics)
	}

	want := []string{"get " + id, "delete " + id}
	if strings.Join(client.requested, ", ") != strings.Join(want, ", ") {
		t.Errorf("requests: got %v, want %v", client.requested, want)
	}
}

func TestFindNexusEndpoint(t *testing.T) {
	const id = "0ac9f14a-3fb8-4526-90be-854c798f9582"
	ctx := context.Background()
	client := &fakeNexusEndpointClient{endpoints: []*nexusv1.Endpoint{
		testNexusEndpoint(id, "first"),
		testNexusEndpoint("1bd0a25b-4ac9-4637-a1cf-965d809fa693", "second"),
	}}

	for _, name := range []string{"", "third"} {
		if endpoint, err := findNexusEndpointByName(ctx, client, name); !errors.Is(err, errNexusEndpointNotFound) {
			t.Errorf("by name %q: got endpoint %v and error %v, want not found", name, endpoint, err)
		}
		if endpoint, err := findNexusEndpoint(ctx, client, name); !errors.Is(err, errNexusEndpointNotFound) {
			t.Errorf("by ID or name %q: got endpoint %v and error %v, want not found", name, endpoint, err)
		}
	}

	if endpoint, err := findNexusEndpointByName(ctx, client, "second"); err != nil || endpoint.GetSpec().GetName() != "second" {
		t.Errorf("by name: got endpoint %v and error %v", endpoint, err)
	}
	if endpoint, err := findNexusEndpoint(ctx, client, strings.ToUpper(id)); err != nil || endpoint.GetId() != id {
		t.Errorf("by upper-case ID: got endpoint %v and error %v", endpoint, err)
	}
}

func TestCanonicalUUID(t *testing.T) {
	cases := map[string]struct {
		want string
		ok   bool
	}{
		"0ac9f14a-3fb8-4526-90be-854c798f9582": {"0ac9f14a-3fb8-4526-90be-854c798f9582", true},
		"0AC9F14A-3FB8-4526-90BE-854C798F9582": {"0ac9f14a-3fb8-4526-90be-854c798f9582", true},
		"my-endpoint":                          {"", false},
		"0ac9f14a3fb8452690be854c798f9582":     {"", false},
		"":                                     {"", false},
	}
	for input, want := range cases {
		got, ok := canonicalUUID(input)
		if got != want.want || ok != want.ok {
			t.Errorf("canonicalUUID(%q): got (%q, %t), want (%q, %t)", input, got, ok, want.want, want.ok)
		}
	}
}

func TestIsNexusEndpointNotFound(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"missing endpoint", status.Error(codes.NotFound, "Nexus endpoint with ID `x` not found"), true},
		{"Nexus disabled on the server", status.Error(codes.NotFound, nexusAPIsDisabledMessage), false},
		{"Nexus disabled, longer message", status.Error(codes.NotFound, "rpc failed: "+nexusAPIsDisabledMessage+" on this cluster"), false},
		{"other status", status.Error(codes.Internal, "boom"), false},
		{"plain error", errors.New("boom"), false},
		{"no error", nil, false},
	}
	for _, c := range cases {
		if got := isNexusEndpointNotFound(c.err); got != c.want {
			t.Errorf("%s: got %t, want %t", c.name, got, c.want)
		}
	}
}

func TestNexusEndpointErrorHint(t *testing.T) {
	const (
		endpointChanged = "The endpoint was changed after Terraform last read it"
		tableChanged    = "does not mean that this endpoint was changed"
	)
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"stale endpoint version", status.Error(codes.FailedPrecondition, "nexus endpoint version mismatch. received: 1 expected 2"), endpointChanged},
		{"stale endpoint version in the database", status.Error(codes.Unavailable, "CreateOrUpdateNexusEndpoint: nexus endpoint version mismatch"), endpointChanged},
		{"stale table version on update", status.Error(codes.Unavailable, "CreateOrUpdateNexusEndpoint: nexus endpoints table version mismatch"), tableChanged},
		{"stale table version on delete", status.Error(codes.Unavailable, "DeleteNexusEndpoint: nexus endpoints table version mismatch"), tableChanged},
		{"stale table version, other code", status.Error(codes.FailedPrecondition, "nexus endpoints table version mismatch. received: 1 expected 2"), tableChanged},
		{"missing target namespace", status.Error(codes.FailedPrecondition, "could not verify namespace referenced by target exists: Namespace x is not found."), ""},
		{"other message", status.Error(codes.FailedPrecondition, "version mismatch"), ""},
		{"plain error", errors.New("nexus endpoint version mismatch"), ""},
		{"no error", nil, ""},
	}
	for _, c := range cases {
		got := nexusEndpointErrorHint(c.err)
		if (c.want == "" && got != "") || (c.want != "" && !strings.Contains(got, c.want)) {
			t.Errorf("%s: got hint %q, want %q", c.name, got, c.want)
		}
	}
}

func TestNexusEndpointExternalURLRegex(t *testing.T) {
	cases := map[string]bool{
		"https://example.com/nexus": true,
		"http://example.com/nexus":  true,
		"HTTPS://example.com/nexus": true,
		"Http://example.com/nexus":  true,
		"ftp://example.com/nexus":   false,
		"example.com/nexus":         false,
		"":                          false,
	}
	for url, want := range cases {
		if got := nexusEndpointExternalURLRegex.MatchString(url); got != want {
			t.Errorf("%q: got %t, want %t", url, got, want)
		}
	}
}

func TestNexusEndpointDescriptionPayload(t *testing.T) {
	if payload := nexusEndpointDescriptionPayload(types.StringNull()); payload != nil {
		t.Errorf("null description: expected no payload, got %v", payload)
	}

	cases := map[string]string{
		"":             `""`,
		"**markdown**": `"**markdown**"`,
	}
	for input, want := range cases {
		payload := nexusEndpointDescriptionPayload(types.StringValue(input))
		if payload == nil {
			t.Fatalf("%q: expected a payload", input)
		}
		if got := string(payload.GetData()); got != want {
			t.Errorf("%q: got data %s, want %s", input, got, want)
		}
		if got := string(payload.GetMetadata()["encoding"]); got != "json/plain" {
			t.Errorf("%q: got encoding %q, want json/plain", input, got)
		}

		decoded, diags := nexusEndpointDescription(payload)
		if len(diags) != 0 {
			t.Errorf("%q: unexpected diagnostics: %v", input, diags)
		}
		if decoded.IsNull() || decoded.ValueString() != input {
			t.Errorf("%q: decoded back as %s", input, decoded)
		}
	}
}

func TestNexusEndpointDescription(t *testing.T) {
	description, diags := nexusEndpointDescription(nil)
	if !description.IsNull() || len(diags) != 0 {
		t.Errorf("missing payload: got %s with diagnostics %v, want null", description, diags)
	}

	description, diags = nexusEndpointDescription(&commonv1.Payload{Metadata: map[string][]byte{"encoding": []byte("json/plain")}})
	if !description.IsNull() || len(diags) != 0 {
		t.Errorf("empty payload: got %s with diagnostics %v, want null", description, diags)
	}

	description, diags = nexusEndpointDescription(&commonv1.Payload{Data: []byte("plain text")})
	if description.ValueString() != "plain text" || len(diags) != 0 {
		t.Errorf("text payload: got %s with diagnostics %v", description, diags)
	}

	description, diags = nexusEndpointDescription(&commonv1.Payload{Data: []byte{0xff, 0xfe}})
	if description.ValueString() != "//4=" {
		t.Errorf("binary payload: got %s, want base64", description)
	}
	if diags.WarningsCount() != 1 || diags.HasError() {
		t.Errorf("binary payload: expected one warning, got %v", diags)
	}

	cases := []struct {
		name     string
		encoding string
		data     string
		want     types.String
	}{
		{"JSON string", "json/plain", `"a \"quoted\" word"`, types.StringValue(`a "quoted" word`)},
		{"JSON string, no encoding", "", `"text"`, types.StringValue("text")},
		{"JSON null", "json/plain", "null", types.StringNull()},
		{"JSON null, no encoding", "", "null", types.StringNull()},
		{"JSON number", "json/plain", "42", types.StringValue("42")},
		{"JSON object", "json/plain", `{"a":1}`, types.StringValue(`{"a":1}`)},
		{"binary text that looks like a JSON string", "binary/plain", `"quoted"`, types.StringValue(`"quoted"`)},
		{"binary text that looks like JSON null", "binary/plain", "null", types.StringValue("null")},
		{"binary text", "binary/plain", "plain text", types.StringValue("plain text")},
	}
	for _, c := range cases {
		payload := &commonv1.Payload{Data: []byte(c.data)}
		if c.encoding != "" {
			payload.Metadata = map[string][]byte{"encoding": []byte(c.encoding)}
		}
		description, diags := nexusEndpointDescription(payload)
		if !description.Equal(c.want) || len(diags) != 0 {
			t.Errorf("%s: got %s with diagnostics %v, want %s", c.name, description, diags, c.want)
		}
	}
}

func TestNexusEndpointModel_EndpointSpec(t *testing.T) {
	worker := NexusEndpointModel{
		Name:        types.StringValue("worker-endpoint"),
		Description: types.StringValue("to workers"),
		WorkerTarget: &NexusEndpointWorkerTargetModel{
			Namespace: types.StringValue("default"),
			TaskQueue: types.StringValue("queue"),
		},
	}
	spec := worker.endpointSpec()
	if spec.GetName() != "worker-endpoint" || spec.GetDescription() == nil {
		t.Errorf("unexpected worker spec: %v", spec)
	}
	if target := spec.GetTarget().GetWorker(); target.GetNamespace() != "default" || target.GetTaskQueue() != "queue" {
		t.Errorf("unexpected worker target: %v", spec.GetTarget())
	}
	if spec.GetTarget().GetExternal() != nil {
		t.Error("worker spec must not have an external target")
	}

	external := NexusEndpointModel{
		Name:           types.StringValue("external-endpoint"),
		Description:    types.StringNull(),
		ExternalTarget: &NexusEndpointExternalTargetModel{Url: types.StringValue("https://example.com/nexus")},
	}
	spec = external.endpointSpec()
	if spec.GetDescription() != nil {
		t.Errorf("expected no description, got %v", spec.GetDescription())
	}
	if spec.GetTarget().GetExternal().GetUrl() != "https://example.com/nexus" || spec.GetTarget().GetWorker() != nil {
		t.Errorf("unexpected external target: %v", spec.GetTarget())
	}
}

func TestNexusEndpointModel_SetFromEndpoint(t *testing.T) {
	model := NexusEndpointModel{
		Description:  types.StringValue("stale"),
		WorkerTarget: &NexusEndpointWorkerTargetModel{Namespace: types.StringValue("default"), TaskQueue: types.StringValue("queue")},
	}

	diags := model.setFromEndpoint(&nexusv1.Endpoint{
		Id:        "0ac9f14a-3fb8-4526-90be-854c798f9582",
		Version:   3,
		UrlPrefix: "/nexus/endpoints/0ac9f14a-3fb8-4526-90be-854c798f9582/services",
		Spec: &nexusv1.EndpointSpec{
			Name: "external-endpoint",
			Target: &nexusv1.EndpointTarget{Variant: &nexusv1.EndpointTarget_External_{
				External: &nexusv1.EndpointTarget_External{Url: "https://example.com/nexus"},
			}},
		},
	})
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if model.Id.ValueString() != "0ac9f14a-3fb8-4526-90be-854c798f9582" || model.Name.ValueString() != "external-endpoint" || model.Version.ValueInt64() != 3 {
		t.Errorf("unexpected model: %+v", model)
	}
	if !model.Description.IsNull() {
		t.Errorf("expected a null description, got %s", model.Description)
	}
	if model.WorkerTarget != nil {
		t.Error("expected the previous worker target to be cleared")
	}
	if model.ExternalTarget == nil || model.ExternalTarget.Url.ValueString() != "https://example.com/nexus" {
		t.Errorf("unexpected external target: %+v", model.ExternalTarget)
	}

	if diags := model.setFromEndpoint(nil); len(diags) != 0 {
		t.Errorf("nil endpoint: unexpected diagnostics: %v", diags)
	}
	if model.ExternalTarget != nil || model.WorkerTarget != nil {
		t.Error("nil endpoint: expected no targets")
	}
}
