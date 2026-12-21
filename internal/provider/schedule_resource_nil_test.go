package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	commonv1 "go.temporal.io/api/common/v1"
	schedulev1 "go.temporal.io/api/schedule/v1"
	taskqueuev1 "go.temporal.io/api/taskqueue/v1"
	workflowv1 "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// TestConvertScheduleSpec_NilSpec verifies that convertScheduleSpec returns nil
// without panicking when called with a nil spec.
func TestConvertScheduleSpec_NilSpec(t *testing.T) {
	model := convertScheduleSpec(nil)
	if model != nil {
		t.Errorf("expected nil for nil input, got %+v", model)
	}
}

// TestConvertScheduleSpec_NilJitter verifies that an absent Jitter field results
// in a null Terraform value rather than a panic.
func TestConvertScheduleSpec_NilJitter(t *testing.T) {
	spec := &schedulev1.ScheduleSpec{TimezoneName: "UTC"}
	model := convertScheduleSpec(spec)
	if model == nil {
		t.Fatal("expected non-nil model")
	}
	if !model.Jitter.IsNull() {
		t.Errorf("expected Jitter to be null when not set, got %q", model.Jitter.ValueString())
	}
}

// TestConvertScheduleSpec_JitterRoundtrip verifies that the Jitter field is
// serialized as a human-readable duration string ("5m") rather than the protobuf
// text format ("seconds:300 nanos:0"), which caused an infinite plan/apply.
func TestConvertScheduleSpec_JitterRoundtrip(t *testing.T) {
	spec := &schedulev1.ScheduleSpec{
		Jitter: durationpb.New(5 * time.Minute),
	}

	model := convertScheduleSpec(spec)
	if model == nil {
		t.Fatal("expected non-nil ScheduleSpecModel")
	}

	got := model.Jitter.ValueString()
	want := "5m"
	if got != want {
		t.Errorf("Jitter: got %q, want %q — would cause infinite plan/apply drift", got, want)
	}
}

// TestConvertFromTemporalSchedule_NilSchedule verifies that ConvertFromTemporalSchedule
// returns an error for a nil schedule without panicking.
func TestConvertFromTemporalSchedule_NilSchedule(t *testing.T) {
	_, err := ConvertFromTemporalSchedule("id", "ns", nil)
	if err == nil {
		t.Error("expected error for nil schedule, got nil")
	}
}

// TestConvertFromTemporalSchedule_NilSpecAndAction verifies that a schedule with
// nil Spec and Action fields does not panic and leaves the model fields nil.
func TestConvertFromTemporalSchedule_NilSpecAndAction(t *testing.T) {
	sched := &schedulev1.Schedule{}
	model, err := ConvertFromTemporalSchedule("id", "default", sched)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model.Spec != nil {
		t.Error("expected Spec to be nil when Schedule.Spec is nil")
	}
	if model.Action != nil {
		t.Error("expected Action to be nil when Schedule.Action is nil")
	}
}

func TestConvertScheduleAction_NilTaskQueue(t *testing.T) {
	action := &schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{
		StartWorkflow: &workflowv1.NewWorkflowExecutionInfo{WorkflowId: "wf"},
	}}

	model, diags := convertScheduleAction(action, false)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if model == nil || model.Workflow == nil {
		t.Fatal("expected a workflow action")
	}
	if got := model.Workflow.TaskQueue.ValueString(); got != "" {
		t.Errorf("expected an empty task queue, got %q", got)
	}
	if !model.Workflow.Input.IsNull() {
		t.Errorf("expected a null input, got %s", model.Workflow.Input)
	}
}

func TestConvertScheduleAction_Input(t *testing.T) {
	newAction := func(payloads ...*commonv1.Payload) *schedulev1.ScheduleAction {
		return &schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{
			StartWorkflow: &workflowv1.NewWorkflowExecutionInfo{
				WorkflowId: "wf",
				TaskQueue:  &taskqueuev1.TaskQueue{Name: "queue"},
				Input:      &commonv1.Payloads{Payloads: payloads},
			},
		}}
	}

	cases := []struct {
		name     string
		action   *schedulev1.ScheduleAction
		want     string
		warnings int
	}{
		{"one JSON argument", newAction(&commonv1.Payload{Data: []byte(`{"key":"value"}`)}), `{"key":"value"}`, 0},
		{"several arguments", newAction(&commonv1.Payload{Data: []byte(`"acct-1"`)}, &commonv1.Payload{Data: []byte(`42`)}), `"acct-1"`, 0},
		{"binary argument", newAction(&commonv1.Payload{Data: []byte{0xff, 0xfe}}), "//4=", 1},
		{"several arguments, the first one binary", newAction(&commonv1.Payload{Data: []byte{0xff, 0xfe}}, &commonv1.Payload{Data: []byte(`42`)}), "//4=", 1},
		{"several arguments, the second one binary", newAction(&commonv1.Payload{Data: []byte(`42`)}, &commonv1.Payload{Data: []byte{0xff, 0xfe}}), "42", 1},
	}
	for _, c := range cases {
		model, diags := convertScheduleAction(c.action, false)
		if diags.HasError() {
			t.Errorf("%s: unexpected error: %v", c.name, diags)
		}
		if diags.WarningsCount() != c.warnings {
			t.Errorf("%s: got %d warnings, want %d: %v", c.name, diags.WarningsCount(), c.warnings, diags)
		}
		if got := model.Workflow.Input.ValueString(); got != c.want {
			t.Errorf("%s: got input %q, want %q", c.name, got, c.want)
		}
	}

	model, diags := convertScheduleAction(newAction(), false)
	if len(diags) != 0 || !model.Workflow.Input.IsNull() {
		t.Errorf("no arguments: got input %s with diagnostics %v, want null", model.Workflow.Input, diags)
	}
}

func TestConvertMemo(t *testing.T) {
	for name, memo := range map[string]*commonv1.Memo{"missing": nil, "empty": {}} {
		result, diags := convertMemo(context.Background(), memo)
		if !result.IsNull() || len(diags) != 0 {
			t.Errorf("%s memo: got %s with diagnostics %v, want null", name, result, diags)
		}
	}

	result, diags := convertMemo(context.Background(), &commonv1.Memo{Fields: map[string]*commonv1.Payload{
		"text":   {Data: []byte(`"plain"`)},
		"number": {Data: []byte(`42`)},
		"object": {Data: []byte(`{"a":1}`)},
	}})
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	got := map[string]string{}
	if d := result.ElementsAs(context.Background(), &got, false); d.HasError() {
		t.Fatalf("unexpected diagnostics: %v", d)
	}
	want := map[string]string{"text": "plain", "number": "42", "object": `{"a":1}`}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestKeepDurationSpelling(t *testing.T) {
	cases := []struct {
		name    string
		prior   types.String
		current types.String
		want    types.String
	}{
		{"same duration, other spelling", types.StringValue("1h30m"), types.StringValue("90m"), types.StringValue("1h30m")},
		{"same spelling", types.StringValue("90m"), types.StringValue("90m"), types.StringValue("90m")},
		{"different duration", types.StringValue("1h30m"), types.StringValue("2h"), types.StringValue("2h")},
		{"no prior value", types.StringNull(), types.StringValue("90m"), types.StringValue("90m")},
		{"unknown prior value", types.StringUnknown(), types.StringValue("90m"), types.StringValue("90m")},
		{"value removed on the server", types.StringValue("90m"), types.StringNull(), types.StringNull()},
		{"prior value is not a duration", types.StringValue("soon"), types.StringValue("90m"), types.StringValue("90m")},
		{"current value is not a duration", types.StringValue("90m"), types.StringValue("soon"), types.StringValue("soon")},
	}
	for _, c := range cases {
		if got := keepDurationSpelling(c.prior, c.current); !got.Equal(c.want) {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestKeepTimeSpelling(t *testing.T) {
	cases := []struct {
		name    string
		prior   types.String
		current types.String
		want    types.String
	}{
		{"same instant, other offset", types.StringValue("2030-01-01T02:00:00+02:00"), types.StringValue("2030-01-01T00:00:00Z"), types.StringValue("2030-01-01T02:00:00+02:00")},
		{"same instant, fractional seconds", types.StringValue("2030-01-01T00:00:00.000Z"), types.StringValue("2030-01-01T00:00:00Z"), types.StringValue("2030-01-01T00:00:00.000Z")},
		{"different instant", types.StringValue("2030-01-01T00:00:00Z"), types.StringValue("2030-01-02T00:00:00Z"), types.StringValue("2030-01-02T00:00:00Z")},
		{"no prior value", types.StringNull(), types.StringValue("2030-01-01T00:00:00Z"), types.StringValue("2030-01-01T00:00:00Z")},
		{"value removed on the server", types.StringValue("2030-01-01T00:00:00Z"), types.StringNull(), types.StringNull()},
		{"prior value is not a time", types.StringValue("tomorrow"), types.StringValue("2030-01-01T00:00:00Z"), types.StringValue("2030-01-01T00:00:00Z")},
	}
	for _, c := range cases {
		if got := keepTimeSpelling(c.prior, c.current); !got.Equal(c.want) {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestSameCompiledScheduleSpec(t *testing.T) {
	spec := &schedulev1.ScheduleSpec{
		StructuredCalendar: []*schedulev1.StructuredCalendarSpec{{
			Minute: []*schedulev1.Range{{Start: 15, End: 15, Step: 1}},
			Hour:   []*schedulev1.Range{{Start: 8, End: 8, Step: 1}},
		}},
		Interval:     []*schedulev1.IntervalSpec{{Interval: durationpb.New(90 * time.Minute)}},
		Jitter:       durationpb.New(time.Minute),
		TimezoneName: "UTC",
	}
	stored, err := protojson.Marshal(compiledScheduleSpec(spec))
	if err != nil {
		t.Fatal(err)
	}

	if !sameCompiledScheduleSpec(stored, spec) {
		t.Error("expected the spec to match what was stored for it")
	}

	otherJitter := &schedulev1.ScheduleSpec{
		StructuredCalendar: spec.StructuredCalendar,
		Interval:           spec.Interval,
		Jitter:             durationpb.New(time.Hour),
		TimezoneName:       "Europe/Berlin",
	}
	if !sameCompiledScheduleSpec(stored, otherJitter) {
		t.Error("jitter and time zone are compared on their own and must not affect the compiled spec")
	}

	otherCalendar := &schedulev1.ScheduleSpec{
		StructuredCalendar: []*schedulev1.StructuredCalendarSpec{{
			Minute: []*schedulev1.Range{{Start: 30, End: 30, Step: 1}},
			Hour:   []*schedulev1.Range{{Start: 9, End: 9, Step: 1}},
		}},
		Interval: spec.Interval,
	}
	if sameCompiledScheduleSpec(stored, otherCalendar) {
		t.Error("a different calendar must not match")
	}

	otherInterval := &schedulev1.ScheduleSpec{
		StructuredCalendar: spec.StructuredCalendar,
		Interval:           []*schedulev1.IntervalSpec{{Interval: durationpb.New(time.Hour)}},
	}
	if sameCompiledScheduleSpec(stored, otherInterval) {
		t.Error("a different interval must not match")
	}

	if sameCompiledScheduleSpec(nil, spec) {
		t.Error("nothing stored must not match")
	}
	if sameCompiledScheduleSpec([]byte("not json"), spec) {
		t.Error("an unreadable stored value must not match")
	}
}

func TestKeepScheduleSpecSpelling(t *testing.T) {
	prior := func() *ScheduleSpecModel {
		return &ScheduleSpecModel{
			Intervals:     []IntervalModel{{Every: types.StringValue("1h30m"), Offset: types.StringValue("1m30s")}},
			CalendarItems: []CalendarModel{{Month: types.StringValue("*"), DayOfWeek: types.StringValue("MON-FRI")}},
			CronItems:     []types.String{types.StringValue("15 8 * * *")},
			Jitter:        types.StringValue("1m30s"),
			StartTime:     types.StringValue("2030-01-01T02:00:00+02:00"),
		}
	}
	current := func() *ScheduleSpecModel {
		return &ScheduleSpecModel{
			Intervals: []IntervalModel{{Every: types.StringValue("90m"), Offset: types.StringValue("90s")}},
			CalendarItems: []CalendarModel{
				{Month: types.StringValue("1-12"), DayOfWeek: types.StringValue("1-5")},
				{Month: types.StringValue("1-12"), DayOfWeek: types.StringValue("0-6")},
			},
			Jitter:    types.StringValue("90s"),
			StartTime: types.StringValue("2030-01-01T00:00:00Z"),
		}
	}

	same := current()
	keepScheduleSpecSpelling(prior(), same, true)
	if len(same.CalendarItems) != 1 || same.CalendarItems[0].DayOfWeek.ValueString() != "MON-FRI" {
		t.Errorf("unchanged spec: expected the calendar items from state, got %+v", same.CalendarItems)
	}
	if len(same.CronItems) != 1 || same.CronItems[0].ValueString() != "15 8 * * *" {
		t.Errorf("unchanged spec: expected the cron items from state, got %+v", same.CronItems)
	}
	if same.Intervals[0].Every.ValueString() != "1h30m" || same.Jitter.ValueString() != "1m30s" || same.StartTime.ValueString() != "2030-01-01T02:00:00+02:00" {
		t.Errorf("unchanged spec: expected the spellings from state, got %+v", same)
	}

	changed := current()
	keepScheduleSpecSpelling(prior(), changed, false)
	if len(changed.CalendarItems) != 2 || changed.CalendarItems[0].DayOfWeek.ValueString() != "1-5" {
		t.Errorf("changed spec: expected the calendar items from the server, got %+v", changed.CalendarItems)
	}
	if changed.CronItems != nil {
		t.Errorf("changed spec: expected no cron items, got %+v", changed.CronItems)
	}
	if changed.Intervals[0].Every.ValueString() != "1h30m" || changed.Intervals[0].Offset.ValueString() != "1m30s" {
		t.Errorf("changed spec: an interval of the same length keeps its spelling, got %+v", changed.Intervals)
	}

	moreIntervals := current()
	moreIntervals.Intervals = append(moreIntervals.Intervals, IntervalModel{Every: types.StringValue("2h")})
	keepScheduleSpecSpelling(prior(), moreIntervals, false)
	if moreIntervals.Intervals[0].Every.ValueString() != "90m" {
		t.Errorf("another number of intervals: expected the values from the server, got %+v", moreIntervals.Intervals)
	}

	keepScheduleSpecSpelling(nil, current(), true)
	keepScheduleSpecSpelling(prior(), nil, true)
}

type failingScheduleClient struct {
	workflowservice.WorkflowServiceClient
}

func (failingScheduleClient) DescribeSchedule(context.Context, *workflowservice.DescribeScheduleRequest, ...grpc.CallOption) (*workflowservice.DescribeScheduleResponse, error) {
	return nil, errors.New("unavailable")
}

type fakeSchedulePrivateState map[string][]byte

func (p fakeSchedulePrivateState) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	if len(value) == 0 {
		delete(p, key)
		return nil
	}
	p[key] = value
	return nil
}

func TestRememberCompiledScheduleSpec_ReadBackFails(t *testing.T) {
	private := fakeSchedulePrivateState{schedulePrivateCompiledSpec: []byte(`{"cronString":["15 8 * * *"]}`)}

	diags := rememberCompiledScheduleSpec(context.Background(), failingScheduleClient{}, &ScheduleResourceModel{}, private)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if stored, ok := private[schedulePrivateCompiledSpec]; ok {
		t.Fatalf("the record of the previous spec was kept: %s", stored)
	}
}

func TestSearchAttributeValueValidator(t *testing.T) {
	cases := map[string]struct {
		value   types.String
		problem string
	}{
		"string":                       {types.StringValue(`"billing"`), ""},
		"number":                       {types.StringValue(`42`), ""},
		"fraction":                     {types.StringValue(`1.5`), ""},
		"fraction with a zero":         {types.StringValue(`1.50`), ""},
		"fraction that is not binary":  {types.StringValue(`0.1`), ""},
		"exponent":                     {types.StringValue(`1e21`), ""},
		"negative zero":                {types.StringValue(`-0.0`), ""},
		"largest exact integer":        {types.StringValue(`9007199254740992`), ""},
		"exact integer above 2^53":     {types.StringValue(`18014398509481984`), ""},
		"boolean":                      {types.StringValue(`true`), ""},
		"list of strings":              {types.StringValue(`["a","b"]`), ""},
		"list of numbers":              {types.StringValue(`[1, 2.5]`), ""},
		"list of booleans":             {types.StringValue(`[true, false]`), ""},
		"list with one number":         {types.StringValue(`[5]`), ""},
		"padded":                       {types.StringValue(" 42\n"), ""},
		"unknown value":                {types.StringUnknown(), ""},
		"null value":                   {types.StringNull(), "A null value is not"},
		"text that is not":             {types.StringValue(`billing`), "is not JSON"},
		"empty string":                 {types.StringValue(``), "is not JSON"},
		"two values":                   {types.StringValue(`1 2`), "is not JSON"},
		"text after the value":         {types.StringValue(`"a" b`), "is not JSON"},
		"JSON null":                    {types.StringValue(`null`), "It has to be a string"},
		"object":                       {types.StringValue(`{"a":1}`), "It has to be a string"},
		"empty list":                   {types.StringValue(`[]`), "An empty list"},
		"integer that is rounded":      {types.StringValue(`9007199254740993`), "the server stores it as 9007199254740992"},
		"fraction that is rounded":     {types.StringValue(`0.1000000000000000055`), "the server stores it as 0.1"},
		"number that becomes zero":     {types.StringValue(`1e-400`), "the server stores it as 0"},
		"number out of range":          {types.StringValue(`1e400`), "The number 1e400 is out of the range"},
		"negative number out of range": {types.StringValue(`-1e400`), "The number -1e400 is out of the range"},
		"list with a rounded number":   {types.StringValue(`[1, 9007199254740993]`), "the server stores it as 9007199254740992"},
		"list with a null":             {types.StringValue(`["a", null]`), "A list can only hold"},
		"list of nulls":                {types.StringValue(`[null]`), "A list can only hold"},
		"list in a list":               {types.StringValue(`[["a"]]`), "A list can only hold"},
		"list with an object":          {types.StringValue(`[{}]`), "A list can only hold"},
		"string and number":            {types.StringValue(`["a", 1]`), "of one type"},
		"number and boolean":           {types.StringValue(`[1, true]`), "of one type"},
	}
	for name, c := range cases {
		resp := &validator.StringResponse{}
		searchAttributeValueValidator{}.ValidateString(context.Background(), validator.StringRequest{
			Path:        path.Root("search_attributes").AtMapKey("Key"),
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

func TestKeepSearchAttributesSpelling(t *testing.T) {
	values := func(elements map[string]attr.Value) types.Map {
		return types.MapValueMust(types.StringType, elements)
	}
	state := values(map[string]attr.Value{"Team": types.StringValue(`"a\u003cb"`), "Level": types.StringValue(`1.5`), "Tags": types.StringValue(`["a","b"]`)})
	respelled := values(map[string]attr.Value{"Team": types.StringValue(`"a<b"`), "Level": types.StringValue(`1.50`), "Tags": types.StringValue(`[ "a",  "b" ]`)})

	cases := map[string]struct {
		state, plan types.Map
		keepState   bool
	}{
		"same values in another spelling": {state, respelled, true},
		"identical":                       {state, state, true},
		"both empty":                      {values(map[string]attr.Value{}), values(map[string]attr.Value{}), true},
		"one value changed":               {state, values(map[string]attr.Value{"Team": types.StringValue(`"a<b"`), "Level": types.StringValue(`2`), "Tags": types.StringValue(`[ "a",  "b" ]`)}), false},
		"one attribute removed":           {state, values(map[string]attr.Value{"Team": types.StringValue(`"a<b"`), "Level": types.StringValue(`1.50`)}), false},
		"one attribute added":             {values(map[string]attr.Value{"Team": types.StringValue(`"a\u003cb"`)}), values(map[string]attr.Value{"Team": types.StringValue(`"a<b"`), "Level": types.StringValue(`1.50`)}), false},
		"all removed":                     {state, values(map[string]attr.Value{}), false},
		"no state":                        {types.MapNull(types.StringType), respelled, false},
		"unknown plan":                    {state, types.MapUnknown(types.StringType), false},
		"unknown value in the plan":       {state, values(map[string]attr.Value{"Team": types.StringValue(`"a<b"`), "Level": types.StringUnknown(), "Tags": types.StringValue(`[ "a",  "b" ]`)}), false},
		"unknown value, empty in state":   {values(map[string]attr.Value{"Team": types.StringValue(``)}), values(map[string]attr.Value{"Team": types.StringUnknown()}), false},
	}
	for name, c := range cases {
		resp := &planmodifier.MapResponse{PlanValue: c.plan}
		keepSearchAttributesSpelling{}.PlanModifyMap(context.Background(), planmodifier.MapRequest{StateValue: c.state, PlanValue: c.plan}, resp)
		want := c.plan
		if c.keepState {
			want = c.state
		}
		if !resp.PlanValue.Equal(want) {
			t.Errorf("%s: got %s, want %s", name, resp.PlanValue, want)
		}
	}
}

func TestSameSearchAttributeValue(t *testing.T) {
	cases := []struct {
		left, right string
		want        bool
	}{
		{`"billing"`, `"billing"`, true},
		{` "padded" ` + "\n", `"padded"`, true},
		{`"a<b>&c"`, `"a\u003cb\u003e\u0026c"`, true},
		{`"\u00e9"`, `"é"`, true},
		{`1.50`, `1.5`, true},
		{`1e21`, `1e+21`, true},
		{`1e21`, `1000000000000000000000`, true},
		{`[ "a",  "b" ]`, `["a","b"]`, true},
		{`true`, `true`, true},
		{`not json`, `not json`, true},
		{`9007199254740993`, `9007199254740992`, false},
		{`"1"`, `1`, false},
		{`1`, `true`, false},
		{`["a","b"]`, `["b","a"]`, false},
		{`["a"]`, `["a","b"]`, false},
		{`["a"]`, `"a"`, false},
		{`true`, `false`, false},
		{`"billing"`, `"operations"`, false},
		{`not json`, `"not json"`, false},
	}
	for _, c := range cases {
		if got := sameSearchAttributeValue(c.left, c.right); got != c.want {
			t.Errorf("%s and %s: got %t, want %t", c.left, c.right, got, c.want)
		}
		if got := sameSearchAttributeValue(c.right, c.left); got != c.want {
			t.Errorf("%s and %s: got %t, want %t", c.right, c.left, got, c.want)
		}
	}
}

func TestConvertToSearchAttributes(t *testing.T) {
	data, diags := types.MapValueFrom(context.Background(), types.StringType, map[string]string{
		"Team":  `"billing"`,
		"Tags":  `[ "a",  "b" ]`,
		"Level": `42`,
	})
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	searchAttributes, diags := convertToSearchAttributes(context.Background(), data)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	want := map[string]string{"Team": `"billing"`, "Tags": `[ "a",  "b" ]`, "Level": `42`}
	if got := scheduleSearchAttributeValues(searchAttributes); !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	for name, payload := range searchAttributes.GetIndexedFields() {
		if got := string(payload.GetMetadata()["encoding"]); got != "json/plain" {
			t.Errorf("%s: got encoding %q, want json/plain", name, got)
		}
	}

	empty, diags := convertToSearchAttributes(context.Background(), types.MapValueMust(types.StringType, map[string]attr.Value{}))
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if empty == nil || len(empty.GetIndexedFields()) != 0 {
		t.Errorf("empty map: got %v, want search attributes without fields", empty)
	}
}

func TestConvertScheduleSearchAttributes(t *testing.T) {
	emptyMap := types.MapValueMust(types.StringType, map[string]attr.Value{})
	filledMap := types.MapValueMust(types.StringType, map[string]attr.Value{"Team": types.StringValue(`"old"`)})
	onServer := &commonv1.SearchAttributes{IndexedFields: map[string]*commonv1.Payload{
		"Team": {Data: []byte(`"billing"`)},
		"Tags": {Data: []byte(`["a","b"]`)},
	}}

	cases := map[string]struct {
		prior  types.Map
		server *commonv1.SearchAttributes
		want   types.Map
	}{
		"none on the server, null in state":          {types.MapNull(types.StringType), nil, types.MapNull(types.StringType)},
		"none on the server, empty map in state":     {emptyMap, &commonv1.SearchAttributes{}, emptyMap},
		"none on the server, values in state":        {filledMap, nil, types.MapNull(types.StringType)},
		"none on the server, unknown in state":       {types.MapUnknown(types.StringType), nil, types.MapNull(types.StringType)},
		"values on the server, null in state":        {types.MapNull(types.StringType), onServer, types.MapValueMust(types.StringType, map[string]attr.Value{"Team": types.StringValue(`"billing"`), "Tags": types.StringValue(`["a","b"]`)})},
		"values on the server, other value in state": {filledMap, onServer, types.MapValueMust(types.StringType, map[string]attr.Value{"Team": types.StringValue(`"billing"`), "Tags": types.StringValue(`["a","b"]`)})},
		"same values in another spelling": {
			types.MapValueMust(types.StringType, map[string]attr.Value{"Team": types.StringValue(` "billing" `), "Tags": types.StringValue(`[ "a",  "b" ]`), "Gone": types.StringValue(`1`)}),
			onServer,
			types.MapValueMust(types.StringType, map[string]attr.Value{"Team": types.StringValue(` "billing" `), "Tags": types.StringValue(`[ "a",  "b" ]`)}),
		},
	}
	for name, c := range cases {
		got, diags := convertScheduleSearchAttributes(context.Background(), c.prior, c.server)
		if diags.HasError() {
			t.Fatalf("%s: unexpected diagnostics: %v", name, diags)
		}
		if !got.Equal(c.want) {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}
}

type staleScheduleClient struct {
	workflowservice.WorkflowServiceClient
	responses []*workflowservice.DescribeScheduleResponse
	calls     int
}

func (c *staleScheduleClient) DescribeSchedule(context.Context, *workflowservice.DescribeScheduleRequest, ...grpc.CallOption) (*workflowservice.DescribeScheduleResponse, error) {
	response := c.responses[min(c.calls, len(c.responses)-1)]
	c.calls++

	return response, nil
}

func TestAwaitScheduleSearchAttributes(t *testing.T) {
	describe := func(value string) *workflowservice.DescribeScheduleResponse {
		return &workflowservice.DescribeScheduleResponse{SearchAttributes: &commonv1.SearchAttributes{
			IndexedFields: map[string]*commonv1.Payload{"Team": {Data: []byte(value)}},
		}}
	}
	want := describe(`"new"`).GetSearchAttributes()

	client := &staleScheduleClient{responses: []*workflowservice.DescribeScheduleResponse{describe(`"old"`), describe(`"old"`), describe(`"new"`)}}
	if _, err := awaitScheduleSearchAttributes(context.Background(), client, &ScheduleResourceModel{}, want, 5*time.Second); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client.calls != 3 {
		t.Errorf("got %d calls, want 3", client.calls)
	}

	client = &staleScheduleClient{responses: []*workflowservice.DescribeScheduleResponse{describe(`"new"`)}}
	respelled := describe(` "\u006eew" `).GetSearchAttributes()
	if _, err := awaitScheduleSearchAttributes(context.Background(), client, &ScheduleResourceModel{}, respelled, 5*time.Second); err != nil {
		t.Fatalf("value in another spelling: unexpected error: %v", err)
	}

	client = &staleScheduleClient{responses: []*workflowservice.DescribeScheduleResponse{{}}}
	if _, err := awaitScheduleSearchAttributes(context.Background(), client, &ScheduleResourceModel{}, &commonv1.SearchAttributes{}, 5*time.Second); err != nil {
		t.Fatalf("removed search attributes: unexpected error: %v", err)
	}
	if client.calls != 1 {
		t.Errorf("removed search attributes: got %d calls, want 1", client.calls)
	}

	client = &staleScheduleClient{responses: []*workflowservice.DescribeScheduleResponse{describe(`"older"`), describe(`"old"`)}}
	observed, err := awaitScheduleSearchAttributes(context.Background(), client, &ScheduleResourceModel{}, want, 250*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), `"old"`) || !strings.Contains(err.Error(), `"new"`) {
		t.Errorf("expected an error with the returned and the expected value, got %v", err)
	}
	if got := scheduleSearchAttributeValues(observed); !maps.Equal(got, map[string]string{"Team": `"old"`}) {
		t.Errorf("expected the search attributes that were returned last, got %v", got)
	}

	client = &staleScheduleClient{responses: []*workflowservice.DescribeScheduleResponse{{}}}
	observed, err = awaitScheduleSearchAttributes(context.Background(), client, &ScheduleResourceModel{}, want, 250*time.Millisecond)
	if err == nil || observed == nil || len(observed.GetIndexedFields()) != 0 {
		t.Errorf("no search attributes on the server: got %v and %v, want an error and an empty set", observed, err)
	}

	observed, err = awaitScheduleSearchAttributes(context.Background(), failingScheduleClient{}, &ScheduleResourceModel{}, want, 5*time.Second)
	if err == nil || observed != nil {
		t.Errorf("expected the error of DescribeSchedule and no search attributes, got %v and %v", observed, err)
	}
}

type fakeScheduleConn struct {
	grpc.ClientConnInterface
	described *workflowservice.DescribeScheduleResponse
}

// The schedule changes at once, and the search attributes stay as they are.
func (c *fakeScheduleConn) Invoke(_ context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	switch method {
	case workflowservice.WorkflowService_UpdateSchedule_FullMethodName:
		request, ok := args.(*workflowservice.UpdateScheduleRequest)
		if !ok {
			return fmt.Errorf("unexpected request %T", args)
		}
		c.described.Schedule = request.GetSchedule()
	case workflowservice.WorkflowService_DescribeSchedule_FullMethodName:
		response, ok := reply.(*workflowservice.DescribeScheduleResponse)
		if !ok {
			return fmt.Errorf("unexpected response %T", reply)
		}
		proto.Merge(response, c.described)
	default:
		return fmt.Errorf("unexpected call of %s", method)
	}

	return nil
}

func TestScheduleResource_UpdateWithUnconfirmedSearchAttributes(t *testing.T) {
	ctx := context.Background()
	r := &ScheduleResource{}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	model := func(cron, team string) *ScheduleResourceModel {
		return &ScheduleResourceModel{
			Namespace:        types.StringValue("default"),
			ScheduleID:       types.StringValue("test"),
			Memo:             types.MapNull(types.StringType),
			SearchAttributes: types.MapValueMust(types.StringType, map[string]attr.Value{"Team": types.StringValue(team)}),
			Spec:             &ScheduleSpecModel{CronItems: []types.String{types.StringValue(cron)}, TimeZone: types.StringValue("UTC")},
			Action: &ScheduleActionModel{Workflow: &WorkflowActionModel{
				WorkflowID:       types.StringValue("test-workflow"),
				WorkflowType:     types.StringValue("TestWorkflow"),
				TaskQueue:        types.StringValue("test-queue"),
				Inputs:           types.ListNull(types.StringType),
				Memo:             types.MapNull(types.StringType),
				SearchAttributes: types.MapNull(types.StringType),
			}},
			State: &ScheduleStateModel{
				Paused:           types.BoolValue(false),
				LimitedActions:   types.BoolValue(false),
				RemainingActions: types.Int64Value(0),
				Notes:            types.StringValue(""),
			},
			Policy: &SchedulePolicyModel{
				Overlap:        types.StringValue("Skip"),
				CatchupWindow:  types.StringValue("5m"),
				PauseOnFailure: types.BoolValue(false),
			},
		}
	}
	state := tfsdk.State{Schema: schemaResp.Schema}
	if diags := state.Set(ctx, model("15 8 * * *", `"old"`)); diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if diags := plan.Set(ctx, model("30 9 * * *", `"new"`)); diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	conn := &fakeScheduleConn{described: &workflowservice.DescribeScheduleResponse{SearchAttributes: &commonv1.SearchAttributes{
		IndexedFields: map[string]*commonv1.Payload{"Team": {Data: []byte(`"other"`)}},
	}}}
	r.client = conn

	resp := &resource.UpdateResponse{State: state}
	// The type of Private is internal to the framework, so the test cannot name it.
	reflect.ValueOf(resp).Elem().FieldByName("Private").Set(reflect.New(reflect.TypeOf(resp.Private).Elem()))

	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, resp)

	if resp.Diagnostics.ErrorsCount() != 1 || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "could not be confirmed") {
		t.Fatalf("expected the error about the search attributes, got %v", resp.Diagnostics)
	}

	var saved ScheduleResourceModel
	if diags := resp.State.Get(ctx, &saved); diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if len(saved.Spec.CronItems) != 1 || saved.Spec.CronItems[0].ValueString() != "30 9 * * *" {
		t.Errorf("state does not have the spec that the server has now: %v", saved.Spec.CronItems)
	}
	if want := types.MapValueMust(types.StringType, map[string]attr.Value{"Team": types.StringValue(`"other"`)}); !saved.SearchAttributes.Equal(want) {
		t.Errorf("state does not have the search attributes that the server returned: got %s, want %s", saved.SearchAttributes, want)
	}

	compiled, diags := resp.Private.GetKey(ctx, schedulePrivateCompiledSpec)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if !sameCompiledScheduleSpec(compiled, conn.described.GetSchedule().GetSpec()) {
		t.Errorf("the spec that the server has now was not remembered: %s", compiled)
	}
}
