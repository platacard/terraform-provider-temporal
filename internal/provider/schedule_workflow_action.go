package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	commonv1 "go.temporal.io/api/common/v1"
	sdkv1 "go.temporal.io/api/sdk/v1"
	workflowv1 "go.temporal.io/api/workflow/v1"
	"google.golang.org/protobuf/types/known/durationpb"
)

type jsonValueValidator struct{}

func (jsonValueValidator) Description(_ context.Context) string {
	return "value must be JSON"
}

func (v jsonValueValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (jsonValueValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsUnknown() {
		return
	}

	if req.ConfigValue.IsNull() {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON Value", "A null value is not JSON. For a JSON null use jsonencode(null).")
		return
	}
	if _, ok := decodeSearchAttributeValue(req.ConfigValue.ValueString()); !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON Value",
			fmt.Sprintf("%q is not JSON. Encode the value, for example with jsonencode(\"billing\").", req.ConfigValue.ValueString()))
	}
}

type positiveDurationValidator struct{}

func (positiveDurationValidator) Description(_ context.Context) string {
	return "value must be a duration greater than zero, for example 30s or 1h30m"
}

func (v positiveDurationValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (positiveDurationValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	duration, err := time.ParseDuration(req.ConfigValue.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Duration",
			fmt.Sprintf("%q is not a duration. Use a value such as 30s or 1h30m.", req.ConfigValue.ValueString()))
		return
	}
	if duration <= 0 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Duration",
			fmt.Sprintf("%s is not greater than zero. Leave the argument out to use the server default.", req.ConfigValue.ValueString()))
	}
}

// The server accepts a schedule whose retry policy it later refuses when it starts the workflow,
// so the workflow would never start.
type retryPolicyValidator struct{}

func (retryPolicyValidator) Description(_ context.Context) string {
	return "maximum_interval must not be less than initial_interval"
}

func (v retryPolicyValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (retryPolicyValidator) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	attributes := req.ConfigValue.Attributes()

	initial, ok := knownDuration(attributes["initial_interval"])
	if !ok {
		return
	}
	maximum, ok := knownDuration(attributes["maximum_interval"])
	if !ok {
		return
	}

	if maximum < initial {
		resp.Diagnostics.AddAttributeError(req.Path.AtName("maximum_interval"), "Invalid Retry Policy",
			fmt.Sprintf("maximum_interval (%s) is less than initial_interval (%s).", maximum, initial))
	}
}

func knownDuration(value attr.Value) (time.Duration, bool) {
	text, ok := value.(types.String)
	if !ok || text.IsNull() || text.IsUnknown() {
		return 0, false
	}

	duration, err := time.ParseDuration(text.ValueString())

	return duration, err == nil
}

func jsonPayload(data string) *commonv1.Payload {
	return &commonv1.Payload{
		Metadata: map[string][]byte{"encoding": []byte("json/plain")},
		Data:     []byte(data),
	}
}

func textPayload(text string) *commonv1.Payload {
	data, _ := json.Marshal(text)

	return jsonPayload(string(data))
}

func setWorkflowActionOptions(ctx context.Context, model *WorkflowActionModel, workflow *workflowv1.NewWorkflowExecutionInfo) diag.Diagnostics {
	var diags diag.Diagnostics

	if len(model.Inputs.Elements()) > 0 {
		var inputs []string
		diags.Append(model.Inputs.ElementsAs(ctx, &inputs, false)...)

		workflow.Input = &commonv1.Payloads{}
		for _, input := range inputs {
			workflow.Input.Payloads = append(workflow.Input.Payloads, jsonPayload(input))
		}
	}

	if model.RetryPolicy != nil {
		retryPolicy, retryDiags := convertToRetryPolicy(ctx, model.RetryPolicy)
		diags.Append(retryDiags...)
		workflow.RetryPolicy = retryPolicy
	}

	if len(model.Memo.Elements()) > 0 {
		values := make(map[string]string)
		diags.Append(model.Memo.ElementsAs(ctx, &values, false)...)

		workflow.Memo = &commonv1.Memo{Fields: make(map[string]*commonv1.Payload, len(values))}
		for key, value := range values {
			workflow.Memo.Fields[key] = jsonPayload(value)
		}
	}

	if len(model.SearchAttributes.Elements()) > 0 {
		searchAttributes, searchDiags := convertToSearchAttributes(ctx, model.SearchAttributes)
		diags.Append(searchDiags...)
		workflow.SearchAttributes = searchAttributes
	}

	if !model.StaticSummary.IsNull() || !model.StaticDetails.IsNull() {
		workflow.UserMetadata = &sdkv1.UserMetadata{}
		if !model.StaticSummary.IsNull() {
			workflow.UserMetadata.Summary = textPayload(model.StaticSummary.ValueString())
		}
		if !model.StaticDetails.IsNull() {
			workflow.UserMetadata.Details = textPayload(model.StaticDetails.ValueString())
		}
	}

	return diags
}

func convertToRetryPolicy(ctx context.Context, model *RetryPolicyModel) (*commonv1.RetryPolicy, diag.Diagnostics) {
	var diags diag.Diagnostics

	policy := &commonv1.RetryPolicy{
		BackoffCoefficient: model.BackoffCoefficient.ValueFloat64(),
		MaximumAttempts:    int32(model.MaximumAttempts.ValueInt64()),
	}

	if !model.InitialInterval.IsNull() {
		interval, err := time.ParseDuration(model.InitialInterval.ValueString())
		if err != nil {
			diags.AddError("Invalid Initial Interval",
				fmt.Sprintf("Unable to parse the initial interval of the retry policy: %s. Error: %s", model.InitialInterval.ValueString(), err))
		}
		policy.InitialInterval = durationpb.New(interval)
	}

	if !model.MaximumInterval.IsNull() {
		interval, err := time.ParseDuration(model.MaximumInterval.ValueString())
		if err != nil {
			diags.AddError("Invalid Maximum Interval",
				fmt.Sprintf("Unable to parse the maximum interval of the retry policy: %s. Error: %s", model.MaximumInterval.ValueString(), err))
		}
		policy.MaximumInterval = durationpb.New(interval)
	}

	if len(model.NonRetryableErrorTypes.Elements()) > 0 {
		diags.Append(model.NonRetryableErrorTypes.ElementsAs(ctx, &policy.NonRetryableErrorTypes, false)...)
	}

	return policy, diags
}

// A data source returns empty collections where the resource keeps null, so that a configuration
// without the argument shows no change.
func readWorkflowActionInputs(workflow *workflowv1.NewWorkflowExecutionInfo, model *WorkflowActionModel, readOnly bool) diag.Diagnostics {
	var diags diag.Diagnostics

	payloads := workflow.GetInput().GetPayloads()
	inputs := make([]attr.Value, 0, len(payloads))
	binary := false
	for _, payload := range payloads {
		text, isBinary := payloadText(payload)
		inputs = append(inputs, types.StringValue(text))
		binary = binary || isBinary
	}

	if binary {
		diags.AddWarning(
			"Binary Workflow Input",
			fmt.Sprintf("The input of workflow %s is not text (it may be encrypted by a payload codec or encoded as protobuf). It is held base64-encoded.", workflow.WorkflowId),
		)
	}

	model.Inputs = types.ListNull(types.StringType)
	if len(payloads) > 0 {
		first, _ := payloadText(payloads[0])
		model.Input = types.StringValue(first)
	}
	if len(inputs) > 0 || readOnly {
		var listDiags diag.Diagnostics
		model.Inputs, listDiags = types.ListValue(types.StringType, inputs)
		diags.Append(listDiags...)
	}

	return diags
}

// State holds the arguments of the workflow in one of the two attributes: in inputs when the
// configuration uses it, or when a schedule that Terraform has not managed yet has several
// arguments, and in input otherwise.
func chooseWorkflowInputAttribute(prior, current *ScheduleActionModel) diag.Diagnostics {
	var diags diag.Diagnostics

	if current == nil || current.Workflow == nil {
		return diags
	}

	usesInput, usesInputs := false, false
	if prior != nil && prior.Workflow != nil {
		usesInput = !prior.Workflow.Input.IsNull()
		usesInputs = !prior.Workflow.Inputs.IsNull()
	}

	arguments := len(current.Workflow.Inputs.Elements())
	if usesInputs || (!usesInput && arguments > 1) {
		current.Workflow.Input = types.StringNull()
		return diags
	}

	current.Workflow.Inputs = types.ListNull(types.StringType)
	if arguments > 1 {
		diags.AddWarning(
			"Multiple Workflow Arguments",
			fmt.Sprintf("The schedule starts workflow %s with %d arguments. action.workflow.input holds only the first one, and updating the schedule with this provider replaces all arguments with that single input. To manage all of them, use action.workflow.inputs.",
				current.Workflow.WorkflowID.ValueString(), arguments),
		)
	}

	return diags
}

func readWorkflowActionOptions(workflow *workflowv1.NewWorkflowExecutionInfo, model *WorkflowActionModel, readOnly bool) diag.Diagnostics {
	var diags diag.Diagnostics

	retryPolicy, retryDiags := convertRetryPolicy(workflow.GetRetryPolicy(), readOnly)
	diags.Append(retryDiags...)
	model.RetryPolicy = retryPolicy

	memo, binary, memoDiags := payloadsToMap(workflow.GetMemo().GetFields(), readOnly)
	diags.Append(memoDiags...)
	model.Memo = memo
	if binary {
		diags.AddWarning(
			"Binary Workflow Memo Value",
			fmt.Sprintf("A memo value of workflow %s is not text (it may be encrypted by a payload codec). It is held base64-encoded.", workflow.WorkflowId),
		)
	}

	searchAttributes, _, searchDiags := payloadsToMap(workflow.GetSearchAttributes().GetIndexedFields(), readOnly)
	diags.Append(searchDiags...)
	model.SearchAttributes = searchAttributes

	model.StaticSummary = userMetadataText(workflow.GetUserMetadata().GetSummary())
	model.StaticDetails = userMetadataText(workflow.GetUserMetadata().GetDetails())

	return diags
}

func convertRetryPolicy(policy *commonv1.RetryPolicy, readOnly bool) (*RetryPolicyModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	if policy == nil {
		return nil, diags
	}

	model := &RetryPolicyModel{
		InitialInterval:        types.StringNull(),
		BackoffCoefficient:     types.Float64Null(),
		MaximumInterval:        types.StringNull(),
		MaximumAttempts:        types.Int64Null(),
		NonRetryableErrorTypes: types.ListNull(types.StringType),
	}

	if policy.InitialInterval != nil {
		model.InitialInterval = types.StringValue(formatDurationCanonical(policy.InitialInterval))
	}
	if policy.BackoffCoefficient != 0 {
		model.BackoffCoefficient = types.Float64Value(policy.BackoffCoefficient)
	}
	if policy.MaximumInterval != nil {
		model.MaximumInterval = types.StringValue(formatDurationCanonical(policy.MaximumInterval))
	}
	if policy.MaximumAttempts != 0 {
		model.MaximumAttempts = types.Int64Value(int64(policy.MaximumAttempts))
	}
	if len(policy.NonRetryableErrorTypes) > 0 || readOnly {
		errorTypes := make([]attr.Value, 0, len(policy.NonRetryableErrorTypes))
		for _, errorType := range policy.NonRetryableErrorTypes {
			errorTypes = append(errorTypes, types.StringValue(errorType))
		}
		model.NonRetryableErrorTypes, diags = types.ListValue(types.StringType, errorTypes)
	}

	return model, diags
}

func payloadsToMap(payloads map[string]*commonv1.Payload, readOnly bool) (types.Map, bool, diag.Diagnostics) {
	if len(payloads) == 0 && !readOnly {
		return types.MapNull(types.StringType), false, nil
	}

	values := make(map[string]attr.Value, len(payloads))
	binary := false
	for key, payload := range payloads {
		text, isBinary := payloadText(payload)
		values[key] = types.StringValue(text)
		binary = binary || isBinary
	}

	result, diags := types.MapValue(types.StringType, values)

	return result, binary, diags
}

func userMetadataText(payload *commonv1.Payload) types.String {
	if payload == nil {
		return types.StringNull()
	}

	var decoded *string
	if err := json.Unmarshal(payload.GetData(), &decoded); err == nil && decoded != nil {
		return types.StringValue(*decoded)
	}

	text, _ := payloadText(payload)

	return types.StringValue(text)
}
