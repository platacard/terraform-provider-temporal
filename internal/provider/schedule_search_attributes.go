package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	commonv1 "go.temporal.io/api/common/v1"
	"go.temporal.io/api/workflowservice/v1"
)

const scheduleSearchAttributesTimeout = 30 * time.Second

// storedAsSent is for attributes that the server never encodes again, those of the workflow that
// a schedule starts: any number is kept as it is written.
type searchAttributeValueValidator struct {
	storedAsSent bool
}

func (searchAttributeValueValidator) Description(_ context.Context) string {
	return "value must be the JSON encoding of a string, a number, a boolean or a non-empty list of them"
}

func (v searchAttributeValueValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v searchAttributeValueValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsUnknown() {
		return
	}

	var problem string
	if req.ConfigValue.IsNull() {
		problem = "A null value is not a search attribute value. Remove the attribute instead."
	} else {
		problem = searchAttributeValueProblem(req.ConfigValue.ValueString(), !v.storedAsSent)
	}
	if problem != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Search Attribute Value", problem)
	}
}

func searchAttributeValueProblem(text string, roundedOnUpdate bool) string {
	value, ok := decodeSearchAttributeValue(text)
	if !ok {
		return fmt.Sprintf("%q is not JSON. Encode the value, for example with jsonencode(\"billing\").", text)
	}

	switch value := value.(type) {
	case string, bool:
		return ""
	case json.Number:
		if roundedOnUpdate {
			return searchAttributeNumberProblem(value)
		}

		return ""
	case []any:
		if len(value) == 0 {
			return "An empty list is not a search attribute value. Remove the attribute instead."
		}
		for _, element := range value {
			switch element := element.(type) {
			case string, bool:
			case json.Number:
				if !roundedOnUpdate {
					break
				}
				if problem := searchAttributeNumberProblem(element); problem != "" {
					return problem
				}
			default:
				return fmt.Sprintf("%s is not a search attribute value. A list can only hold strings, numbers or booleans.", text)
			}
			if reflect.TypeOf(element) != reflect.TypeOf(value[0]) {
				return fmt.Sprintf("%s is not a search attribute value. The elements of a list have to be of one type.", text)
			}
		}

		return ""
	default:
		return fmt.Sprintf("%s is not a search attribute value. It has to be a string, a number, a boolean or a list.", text)
	}
}

// On an update the server decodes a number into a float64 and encodes it again, so a number
// that does not survive this comes back changed.
func searchAttributeNumberProblem(number json.Number) string {
	float, err := strconv.ParseFloat(number.String(), 64)
	if err != nil {
		return fmt.Sprintf("The number %s is out of the range of a 64-bit floating point number.", number)
	}
	stored, _ := json.Marshal(float)
	if !sameSearchAttributeValue(number.String(), string(stored)) {
		return fmt.Sprintf("The number %s cannot be kept exactly: when the schedule is updated, the server stores it as %s.", number, stored)
	}

	return ""
}

// Terraform accepts a planned value that differs from the configuration only when it is the
// value from state, so state is kept when every value means the same as the configured one.
type keepSearchAttributesSpelling struct{}

func (keepSearchAttributesSpelling) Description(context.Context) string {
	return "Keeps the search attributes from state when the configured values mean the same."
}

func (m keepSearchAttributesSpelling) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (keepSearchAttributesSpelling) PlanModifyMap(_ context.Context, req planmodifier.MapRequest, resp *planmodifier.MapResponse) {
	planned, ok := knownSearchAttributeValues(req.PlanValue)
	if !ok {
		return
	}
	prior, ok := knownSearchAttributeValues(req.StateValue)
	if !ok {
		return
	}
	if sameSearchAttributeValues(planned, prior) {
		resp.PlanValue = req.StateValue
	}
}

func knownSearchAttributeValues(data types.Map) (map[string]string, bool) {
	if data.IsNull() || data.IsUnknown() {
		return nil, false
	}

	values := make(map[string]string, len(data.Elements()))
	for name, element := range data.Elements() {
		value, ok := element.(types.String)
		if !ok || value.IsNull() || value.IsUnknown() {
			return nil, false
		}
		values[name] = value.ValueString()
	}

	return values, true
}

func convertToSearchAttributes(ctx context.Context, data types.Map) (*commonv1.SearchAttributes, diag.Diagnostics) {
	elements := make(map[string]string)
	diags := data.ElementsAs(ctx, &elements, false)

	searchAttributes := &commonv1.SearchAttributes{
		IndexedFields: make(map[string]*commonv1.Payload, len(elements)),
	}
	for name, value := range elements {
		searchAttributes.IndexedFields[name] = &commonv1.Payload{
			Metadata: map[string][]byte{"encoding": []byte("json/plain")},
			Data:     []byte(value),
		}
	}

	return searchAttributes, diags
}

func scheduleSearchAttributeValues(searchAttributes *commonv1.SearchAttributes) map[string]string {
	values := make(map[string]string, len(searchAttributes.GetIndexedFields()))
	for name, payload := range searchAttributes.GetIndexedFields() {
		values[name] = string(payload.GetData())
	}

	return values
}

func scheduleSearchAttributesToMap(ctx context.Context, searchAttributes *commonv1.SearchAttributes) (types.Map, diag.Diagnostics) {
	return types.MapValueFrom(ctx, types.StringType, scheduleSearchAttributeValues(searchAttributes))
}

// A schedule without search attributes reads as null, or as an empty map when state holds one,
// so that "search_attributes = {}" in the configuration shows no change.
//
// On an update the server may encode a value again: "1.50" can come back as "1.5" and "<" as
// "\u003c". A value that still means the same keeps the spelling from state.
func convertScheduleSearchAttributes(ctx context.Context, prior types.Map, searchAttributes *commonv1.SearchAttributes) (types.Map, diag.Diagnostics) {
	values := scheduleSearchAttributeValues(searchAttributes)
	if len(values) == 0 && (prior.IsNull() || prior.IsUnknown() || len(prior.Elements()) > 0) {
		return types.MapNull(types.StringType), nil
	}

	for name, element := range prior.Elements() {
		priorValue, ok := element.(types.String)
		if !ok {
			continue
		}
		if value, found := values[name]; found && sameSearchAttributeValue(priorValue.ValueString(), value) {
			values[name] = priorValue.ValueString()
		}
	}

	return types.MapValueFrom(ctx, types.StringType, values)
}

func sameSearchAttributeValues(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for name, value := range left {
		other, found := right[name]
		if !found || !sameSearchAttributeValue(value, other) {
			return false
		}
	}

	return true
}

func sameSearchAttributeValue(left, right string) bool {
	if left == right {
		return true
	}

	leftValue, leftOK := decodeSearchAttributeValue(left)
	rightValue, rightOK := decodeSearchAttributeValue(right)

	return leftOK && rightOK && sameJSONValue(leftValue, rightValue)
}

func decodeSearchAttributeValue(value string) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()

	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return nil, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, false
	}

	return decoded, true
}

// Numbers are compared exactly, so a number that the server has rounded counts as changed.
func sameJSONValue(left, right any) bool {
	switch left := left.(type) {
	case json.Number:
		right, ok := right.(json.Number)
		if !ok {
			return false
		}
		leftNumber, leftOK := new(big.Rat).SetString(left.String())
		rightNumber, rightOK := new(big.Rat).SetString(right.String())

		return leftOK && rightOK && leftNumber.Cmp(rightNumber) == 0
	case []any:
		right, ok := right.([]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for i := range left {
			if !sameJSONValue(left[i], right[i]) {
				return false
			}
		}

		return true
	default:
		return reflect.DeepEqual(left, right)
	}
}

// The server applies search attributes a moment after UpdateSchedule returns, and until then
// DescribeSchedule returns the previous ones.
//
// The search attributes that the server returned last come back with the error.
func awaitScheduleSearchAttributes(ctx context.Context, client workflowservice.WorkflowServiceClient, data *ScheduleResourceModel, searchAttributes *commonv1.SearchAttributes, timeout time.Duration) (*commonv1.SearchAttributes, error) {
	want := scheduleSearchAttributeValues(searchAttributes)
	var observed *commonv1.SearchAttributes

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	deadline := time.After(timeout)

	for {
		describeResp, err := client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{
			Namespace:  data.Namespace.ValueString(),
			ScheduleId: data.ScheduleID.ValueString(),
		})
		if err != nil {
			return observed, err
		}
		observed = describeResp.GetSearchAttributes()
		if observed == nil {
			observed = &commonv1.SearchAttributes{}
		}
		got := scheduleSearchAttributeValues(observed)
		if sameSearchAttributeValues(got, want) {
			return observed, nil
		}

		select {
		case <-ticker.C:
		case <-deadline:
			return observed, fmt.Errorf("after %s the server returns %v, expected %v", timeout, got, want)
		case <-ctx.Done():
			return observed, ctx.Err()
		}
	}
}
