package provider

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	commonv1 "go.temporal.io/api/common/v1"
	schedulev1 "go.temporal.io/api/schedule/v1"
	sdkv1 "go.temporal.io/api/sdk/v1"
	workflowv1 "go.temporal.io/api/workflow/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
)

func stringList(values ...string) types.List {
	elements := make([]attr.Value, 0, len(values))
	for _, value := range values {
		elements = append(elements, types.StringValue(value))
	}

	return types.ListValueMust(types.StringType, elements)
}

func stringMap(values map[string]string) types.Map {
	elements := make(map[string]attr.Value, len(values))
	for key, value := range values {
		elements[key] = types.StringValue(value)
	}

	return types.MapValueMust(types.StringType, elements)
}

func TestJSONValueValidator(t *testing.T) {
	cases := map[string]struct {
		value   types.String
		problem string
	}{
		"string":        {types.StringValue(`"billing"`), ""},
		"number":        {types.StringValue(`9007199254740993`), ""},
		"object":        {types.StringValue(`{"team": "payments"}`), ""},
		"list":          {types.StringValue(`[1, "a", null]`), ""},
		"JSON null":     {types.StringValue(`null`), ""},
		"unknown value": {types.StringUnknown(), ""},
		"null value":    {types.StringNull(), "A null value is not JSON"},
		"plain text":    {types.StringValue(`billing`), "is not JSON"},
		"empty string":  {types.StringValue(``), "is not JSON"},
		"two values":    {types.StringValue(`1 2`), "is not JSON"},
	}
	for name, c := range cases {
		resp := &validator.StringResponse{}
		jsonValueValidator{}.ValidateString(context.Background(), validator.StringRequest{
			Path:        path.Root("action").AtName("workflow").AtName("memo").AtMapKey("key"),
			ConfigValue: c.value,
		}, resp)
		if c.problem == "" {
			if resp.Diagnostics.HasError() {
				t.Errorf("%s: unexpected diagnostics: %v", name, resp.Diagnostics)
			}
			continue
		}
		if resp.Diagnostics.ErrorsCount() != 1 || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), c.problem) {
			t.Errorf("%s: expected one error with %q, got %v", name, c.problem, resp.Diagnostics)
		}
	}
}

func TestPositiveDurationValidator(t *testing.T) {
	cases := map[string]struct {
		value   types.String
		problem string
	}{
		"seconds":       {types.StringValue("30s"), ""},
		"mixed units":   {types.StringValue("1h30m"), ""},
		"milliseconds":  {types.StringValue("500ms"), ""},
		"null value":    {types.StringNull(), ""},
		"unknown value": {types.StringUnknown(), ""},
		"zero":          {types.StringValue("0s"), "is not greater than zero"},
		"negative":      {types.StringValue("-1s"), "is not greater than zero"},
		"no unit":       {types.StringValue("30"), "is not a duration"},
		"text":          {types.StringValue("soon"), "is not a duration"},
		"empty string":  {types.StringValue(""), "is not a duration"},
	}
	for name, c := range cases {
		resp := &validator.StringResponse{}
		positiveDurationValidator{}.ValidateString(context.Background(), validator.StringRequest{
			Path:        path.Root("initial_interval"),
			ConfigValue: c.value,
		}, resp)
		if c.problem == "" {
			if resp.Diagnostics.HasError() {
				t.Errorf("%s: unexpected diagnostics: %v", name, resp.Diagnostics)
			}
			continue
		}
		if resp.Diagnostics.ErrorsCount() != 1 || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), c.problem) {
			t.Errorf("%s: expected one error with %q, got %v", name, c.problem, resp.Diagnostics)
		}
	}
}

func TestRetryPolicyValidator(t *testing.T) {
	attributeTypes := map[string]attr.Type{
		"initial_interval": types.StringType,
		"maximum_interval": types.StringType,
	}
	policy := func(initial, maximum types.String) types.Object {
		return types.ObjectValueMust(attributeTypes, map[string]attr.Value{"initial_interval": initial, "maximum_interval": maximum})
	}

	cases := map[string]struct {
		value   types.Object
		problem bool
	}{
		"maximum above initial":      {policy(types.StringValue("1s"), types.StringValue("100s")), false},
		"maximum equal to initial":   {policy(types.StringValue("60s"), types.StringValue("1m")), false},
		"maximum below initial":      {policy(types.StringValue("10s"), types.StringValue("1s")), true},
		"other units":                {policy(types.StringValue("2m"), types.StringValue("90s")), true},
		"only initial":               {policy(types.StringValue("10s"), types.StringNull()), false},
		"only maximum":               {policy(types.StringNull(), types.StringValue("1s")), false},
		"unknown initial":            {policy(types.StringUnknown(), types.StringValue("1s")), false},
		"unknown maximum":            {policy(types.StringValue("10s"), types.StringUnknown()), false},
		"initial is not a duration":  {policy(types.StringValue("soon"), types.StringValue("1s")), false},
		"null policy":                {types.ObjectNull(attributeTypes), false},
		"unknown policy":             {types.ObjectUnknown(attributeTypes), false},
		"policy without an argument": {policy(types.StringNull(), types.StringNull()), false},
	}
	for name, c := range cases {
		resp := &validator.ObjectResponse{}
		retryPolicyValidator{}.ValidateObject(context.Background(), validator.ObjectRequest{
			Path:        path.Root("retry_policy"),
			ConfigValue: c.value,
		}, resp)
		if resp.Diagnostics.HasError() != c.problem {
			t.Errorf("%s: got diagnostics %v, expected an error: %t", name, resp.Diagnostics, c.problem)
		}
		if c.problem && !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "is less than initial_interval") {
			t.Errorf("%s: unexpected diagnostics: %v", name, resp.Diagnostics)
		}
	}
}

func TestSearchAttributeValueValidator_StoredAsSent(t *testing.T) {
	cases := map[string]struct {
		value   types.String
		problem string
	}{
		"integer above 2^53":       {types.StringValue(`9007199254740993`), ""},
		"long fraction":            {types.StringValue(`0.1000000000000000055`), ""},
		"list with a long integer": {types.StringValue(`[1, 9007199254740993]`), ""},
		"string":                   {types.StringValue(`"billing"`), ""},
		"null value":               {types.StringNull(), "A null value is not"},
		"JSON null":                {types.StringValue(`null`), "It has to be a string"},
		"empty list":               {types.StringValue(`[]`), "An empty list"},
		"object":                   {types.StringValue(`{"a":1}`), "It has to be a string"},
		"string and number":        {types.StringValue(`["a", 1]`), "of one type"},
		"text that is not JSON":    {types.StringValue(`billing`), "is not JSON"},
	}
	for name, c := range cases {
		resp := &validator.StringResponse{}
		searchAttributeValueValidator{storedAsSent: true}.ValidateString(context.Background(), validator.StringRequest{
			Path:        path.Root("action").AtName("workflow").AtName("search_attributes").AtMapKey("Key"),
			ConfigValue: c.value,
		}, resp)
		if c.problem == "" {
			if resp.Diagnostics.HasError() {
				t.Errorf("%s: unexpected diagnostics: %v", name, resp.Diagnostics)
			}
			continue
		}
		if resp.Diagnostics.ErrorsCount() != 1 || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), c.problem) {
			t.Errorf("%s: expected one error with %q, got %v", name, c.problem, resp.Diagnostics)
		}
	}
}

func TestWorkflowActionOptions_RoundTrip(t *testing.T) {
	ctx := context.Background()
	model := &WorkflowActionModel{
		Input:  types.StringNull(),
		Inputs: stringList(`"acct-1"`, `{"a": 1}`),
		RetryPolicy: &RetryPolicyModel{
			InitialInterval:        types.StringValue("90s"),
			BackoffCoefficient:     types.Float64Value(1.5),
			MaximumInterval:        types.StringValue("500ms"),
			MaximumAttempts:        types.Int64Value(5),
			NonRetryableErrorTypes: stringList("Fatal", "Denied"),
		},
		Memo:             stringMap(map[string]string{"team": `"payments"`, "limits": `{ "daily":  9007199254740993 }`}),
		SearchAttributes: stringMap(map[string]string{"Team": `"a<b"`, "Count": `9007199254740993`}),
		StaticSummary:    types.StringValue("Nightly <report>"),
		StaticDetails:    types.StringValue("Line one\nLine \"two\""),
	}

	workflow := &workflowv1.NewWorkflowExecutionInfo{WorkflowId: "wf"}
	if diags := setWorkflowActionOptions(ctx, model, workflow); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if got := workflow.GetInput().GetPayloads(); len(got) != 2 || string(got[1].GetData()) != `{"a": 1}` || string(got[1].GetMetadata()["encoding"]) != "json/plain" {
		t.Errorf("unexpected input payloads: %v", got)
	}
	if got := workflow.GetMemo().GetFields()["limits"]; string(got.GetData()) != `{ "daily":  9007199254740993 }` || string(got.GetMetadata()["encoding"]) != "json/plain" {
		t.Errorf("the memo value is not sent as written: %v", got)
	}
	if got := workflow.GetSearchAttributes().GetIndexedFields()["Count"]; string(got.GetData()) != `9007199254740993` || string(got.GetMetadata()["encoding"]) != "json/plain" {
		t.Errorf("the search attribute is not sent as written: %v", got)
	}
	if got := workflow.GetUserMetadata().GetSummary(); string(got.GetMetadata()["encoding"]) != "json/plain" || !strings.HasPrefix(string(got.GetData()), `"Nightly `) {
		t.Errorf("the summary is not sent as a JSON string: %v", got)
	}
	wantPolicy := &commonv1.RetryPolicy{
		InitialInterval:        durationpb.New(90 * time.Second),
		BackoffCoefficient:     1.5,
		MaximumInterval:        durationpb.New(500 * time.Millisecond),
		MaximumAttempts:        5,
		NonRetryableErrorTypes: []string{"Fatal", "Denied"},
	}
	if got, want := protojson.Format(workflow.GetRetryPolicy()), protojson.Format(wantPolicy); got != want {
		t.Errorf("got retry policy %s, want %s", got, want)
	}

	for _, readOnly := range []bool{false, true} {
		read := &WorkflowActionModel{}
		diags := readWorkflowActionInputs(workflow, read, readOnly)
		diags.Append(readWorkflowActionOptions(workflow, read, readOnly)...)
		if len(diags) != 0 {
			t.Fatalf("read-only %t: unexpected diagnostics: %v", readOnly, diags)
		}

		if !read.Inputs.Equal(model.Inputs) || read.Input.ValueString() != `"acct-1"` {
			t.Errorf("read-only %t: got input %s and inputs %s", readOnly, read.Input, read.Inputs)
		}
		if !read.Memo.Equal(model.Memo) || !read.SearchAttributes.Equal(model.SearchAttributes) {
			t.Errorf("read-only %t: got memo %s and search attributes %s", readOnly, read.Memo, read.SearchAttributes)
		}
		if !read.StaticSummary.Equal(model.StaticSummary) || !read.StaticDetails.Equal(model.StaticDetails) {
			t.Errorf("read-only %t: got summary %s and details %s", readOnly, read.StaticSummary, read.StaticDetails)
		}
		policy := read.RetryPolicy
		if policy == nil || policy.InitialInterval.ValueString() != "90s" || policy.MaximumInterval.ValueString() != "500ms" ||
			policy.BackoffCoefficient.ValueFloat64() != 1.5 || policy.MaximumAttempts.ValueInt64() != 5 ||
			!policy.NonRetryableErrorTypes.Equal(model.RetryPolicy.NonRetryableErrorTypes) {
			t.Errorf("read-only %t: got retry policy %+v", readOnly, policy)
		}
	}
}

func TestWorkflowActionOptions_NothingSet(t *testing.T) {
	model := &WorkflowActionModel{
		Inputs:           types.ListNull(types.StringType),
		Memo:             types.MapNull(types.StringType),
		SearchAttributes: types.MapNull(types.StringType),
	}
	workflow := &workflowv1.NewWorkflowExecutionInfo{WorkflowId: "wf"}
	if diags := setWorkflowActionOptions(context.Background(), model, workflow); len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if workflow.Input != nil || workflow.RetryPolicy != nil || workflow.Memo != nil || workflow.SearchAttributes != nil || workflow.UserMetadata != nil {
		t.Errorf("nothing is configured, but the request has %v", workflow)
	}

	// The server returns empty messages for a schedule that was created with them.
	for name, workflow := range map[string]*workflowv1.NewWorkflowExecutionInfo{
		"missing": {WorkflowId: "wf"},
		"empty": {
			WorkflowId:       "wf",
			Input:            &commonv1.Payloads{},
			Memo:             &commonv1.Memo{},
			SearchAttributes: &commonv1.SearchAttributes{},
			UserMetadata:     &sdkv1.UserMetadata{},
		},
	} {
		read := &WorkflowActionModel{Input: types.StringNull()}
		diags := readWorkflowActionInputs(workflow, read, false)
		diags.Append(readWorkflowActionOptions(workflow, read, false)...)
		if len(diags) != 0 {
			t.Fatalf("%s: unexpected diagnostics: %v", name, diags)
		}
		if !read.Input.IsNull() || !read.Inputs.IsNull() || !read.Memo.IsNull() || !read.SearchAttributes.IsNull() ||
			!read.StaticSummary.IsNull() || !read.StaticDetails.IsNull() || read.RetryPolicy != nil {
			t.Errorf("%s: expected null values for the resource, got %+v", name, read)
		}

		readOnly := &WorkflowActionModel{Input: types.StringNull()}
		diags = readWorkflowActionInputs(workflow, readOnly, true)
		diags.Append(readWorkflowActionOptions(workflow, readOnly, true)...)
		if len(diags) != 0 {
			t.Fatalf("%s: unexpected diagnostics: %v", name, diags)
		}
		if readOnly.Inputs.IsNull() || len(readOnly.Inputs.Elements()) != 0 || readOnly.Memo.IsNull() || len(readOnly.Memo.Elements()) != 0 ||
			readOnly.SearchAttributes.IsNull() || len(readOnly.SearchAttributes.Elements()) != 0 {
			t.Errorf("%s: expected empty collections for the data source, got %+v", name, readOnly)
		}
		if !readOnly.Input.IsNull() || !readOnly.StaticSummary.IsNull() || readOnly.RetryPolicy != nil {
			t.Errorf("%s: expected null values for the data source, got %+v", name, readOnly)
		}
	}
}

func TestConvertRetryPolicy(t *testing.T) {
	if model, diags := convertRetryPolicy(nil, false); model != nil || len(diags) != 0 {
		t.Errorf("no policy: got %+v with diagnostics %v", model, diags)
	}

	// An empty policy is not the same as no policy: the workflow is retried with the server defaults.
	model, diags := convertRetryPolicy(&commonv1.RetryPolicy{}, false)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if model == nil || !model.InitialInterval.IsNull() || !model.BackoffCoefficient.IsNull() || !model.MaximumInterval.IsNull() ||
		!model.MaximumAttempts.IsNull() || !model.NonRetryableErrorTypes.IsNull() {
		t.Errorf("empty policy: expected an object with null arguments, got %+v", model)
	}

	model, diags = convertRetryPolicy(&commonv1.RetryPolicy{}, true)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if model.NonRetryableErrorTypes.IsNull() || len(model.NonRetryableErrorTypes.Elements()) != 0 {
		t.Errorf("empty policy in a data source: expected an empty list, got %s", model.NonRetryableErrorTypes)
	}

	model, _ = convertRetryPolicy(&commonv1.RetryPolicy{InitialInterval: durationpb.New(0), MaximumAttempts: 1}, false)
	if model.InitialInterval.ValueString() != "0s" || model.MaximumAttempts.ValueInt64() != 1 {
		t.Errorf("got %+v, want an initial interval of 0s and one attempt", model)
	}
}

func TestUserMetadataText(t *testing.T) {
	cases := map[string]struct {
		payload *commonv1.Payload
		want    types.String
	}{
		"missing":          {nil, types.StringNull()},
		"JSON string":      {jsonPayload(`"a\u003cb"`), types.StringValue("a<b")},
		"empty string":     {jsonPayload(`""`), types.StringValue("")},
		"other JSON value": {jsonPayload(`{"a":1}`), types.StringValue(`{"a":1}`)},
		"JSON null":        {jsonPayload(`null`), types.StringValue(`null`)},
		"no data":          {&commonv1.Payload{}, types.StringValue("")},
		"binary":           {&commonv1.Payload{Data: []byte{0xff, 0xfe}}, types.StringValue("//4=")},
	}
	for name, c := range cases {
		if got := userMetadataText(c.payload); !got.Equal(c.want) {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}

	if got := userMetadataText(textPayload("Line one\nLine \"two\" <b>")); got.ValueString() != "Line one\nLine \"two\" <b>" {
		t.Errorf("a text does not survive being written and read: %s", got)
	}
}

func TestReadWorkflowActionOptions_BinaryMemo(t *testing.T) {
	workflow := &workflowv1.NewWorkflowExecutionInfo{
		WorkflowId: "wf",
		Memo:       &commonv1.Memo{Fields: map[string]*commonv1.Payload{"key": {Data: []byte{0xff, 0xfe}}}},
	}
	read := &WorkflowActionModel{}
	diags := readWorkflowActionOptions(workflow, read, false)
	if diags.HasError() || diags.WarningsCount() != 1 || diags[0].Summary() != "Binary Workflow Memo Value" {
		t.Fatalf("expected one warning about the memo, got %v", diags)
	}
	if want := stringMap(map[string]string{"key": "//4="}); !read.Memo.Equal(want) {
		t.Errorf("got memo %s, want %s", read.Memo, want)
	}
}

func TestChooseWorkflowInputAttribute(t *testing.T) {
	action := func(input types.String, inputs types.List) *ScheduleActionModel {
		return &ScheduleActionModel{Workflow: &WorkflowActionModel{WorkflowID: types.StringValue("wf"), Input: input, Inputs: inputs}}
	}
	none := types.ListNull(types.StringType)

	cases := map[string]struct {
		prior      *ScheduleActionModel
		arguments  []string
		wantInput  types.String
		wantInputs types.List
		warnings   int
	}{
		"state uses input, one argument":            {action(types.StringValue(`1`), none), []string{`2`}, types.StringValue(`2`), none, 0},
		"state uses input, several arguments":       {action(types.StringValue(`1`), none), []string{`1`, `2`}, types.StringValue(`1`), none, 1},
		"state uses input, no arguments":            {action(types.StringValue(`1`), none), nil, types.StringNull(), none, 0},
		"state uses inputs, several arguments":      {action(types.StringNull(), stringList(`1`, `2`)), []string{`1`, `3`}, types.StringNull(), stringList(`1`, `3`), 0},
		"state uses inputs, one argument":           {action(types.StringNull(), stringList(`1`, `2`)), []string{`1`}, types.StringNull(), stringList(`1`), 0},
		"state uses inputs, no arguments":           {action(types.StringNull(), stringList(`1`, `2`)), nil, types.StringNull(), none, 0},
		"state has no input, one argument":          {action(types.StringNull(), none), []string{`1`}, types.StringValue(`1`), none, 0},
		"state has no input, several arguments":     {action(types.StringNull(), none), []string{`1`, `2`}, types.StringNull(), stringList(`1`, `2`), 0},
		"state has no input, no arguments":          {action(types.StringNull(), none), nil, types.StringNull(), none, 0},
		"imported schedule, one argument":           {nil, []string{`1`}, types.StringValue(`1`), none, 0},
		"imported schedule, several arguments":      {nil, []string{`1`, `2`}, types.StringNull(), stringList(`1`, `2`), 0},
		"imported schedule, no arguments":           {nil, nil, types.StringNull(), none, 0},
		"state without a workflow, several of them": {&ScheduleActionModel{}, []string{`1`, `2`}, types.StringNull(), stringList(`1`, `2`), 0},
	}
	for name, c := range cases {
		workflow := &workflowv1.NewWorkflowExecutionInfo{WorkflowId: "wf"}
		if c.arguments != nil {
			workflow.Input = &commonv1.Payloads{}
			for _, argument := range c.arguments {
				workflow.Input.Payloads = append(workflow.Input.Payloads, jsonPayload(argument))
			}
		}
		current, diags := convertScheduleAction(&schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{StartWorkflow: workflow}}, false)
		diags.Append(chooseWorkflowInputAttribute(c.prior, current)...)

		if diags.HasError() || diags.WarningsCount() != c.warnings {
			t.Errorf("%s: got diagnostics %v, want %d warnings", name, diags, c.warnings)
		}
		if c.warnings == 1 && !strings.Contains(diags[0].Detail(), "action.workflow.inputs") {
			t.Errorf("%s: the warning does not name the attribute for several arguments: %s", name, diags[0].Detail())
		}
		if !current.Workflow.Input.Equal(c.wantInput) || !current.Workflow.Inputs.Equal(c.wantInputs) {
			t.Errorf("%s: got input %s and inputs %s, want %s and %s", name, current.Workflow.Input, current.Workflow.Inputs, c.wantInput, c.wantInputs)
		}
	}

	if diags := chooseWorkflowInputAttribute(action(types.StringNull(), none), nil); len(diags) != 0 {
		t.Errorf("no action: unexpected diagnostics: %v", diags)
	}
	if diags := chooseWorkflowInputAttribute(nil, &ScheduleActionModel{}); len(diags) != 0 {
		t.Errorf("no workflow: unexpected diagnostics: %v", diags)
	}
}

func TestKeepScheduleActionSpelling_RetryPolicy(t *testing.T) {
	action := func(initial, maximum string) *ScheduleActionModel {
		return &ScheduleActionModel{Workflow: &WorkflowActionModel{RetryPolicy: &RetryPolicyModel{
			InitialInterval: types.StringValue(initial),
			MaximumInterval: types.StringValue(maximum),
		}}}
	}

	current := action("90s", "2h")
	keepScheduleActionSpelling(action("1m30s", "1h"), current)
	if got := current.Workflow.RetryPolicy; got.InitialInterval.ValueString() != "1m30s" || got.MaximumInterval.ValueString() != "2h" {
		t.Errorf("expected the spelling from state for the same interval and the server value for a changed one, got %+v", got)
	}

	withoutPolicy := &ScheduleActionModel{Workflow: &WorkflowActionModel{}}
	keepScheduleActionSpelling(action("1m30s", "1h"), withoutPolicy)
	if withoutPolicy.Workflow.RetryPolicy != nil {
		t.Errorf("a policy removed on the server must stay removed, got %+v", withoutPolicy.Workflow.RetryPolicy)
	}

	added := action("90s", "2h")
	keepScheduleActionSpelling(&ScheduleActionModel{Workflow: &WorkflowActionModel{}}, added)
	if got := added.Workflow.RetryPolicy; got.InitialInterval.ValueString() != "90s" {
		t.Errorf("a policy added on the server keeps its values, got %+v", got)
	}
}
