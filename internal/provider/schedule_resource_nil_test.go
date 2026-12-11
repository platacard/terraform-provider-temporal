package provider

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	commonv1 "go.temporal.io/api/common/v1"
	schedulev1 "go.temporal.io/api/schedule/v1"
	taskqueuev1 "go.temporal.io/api/taskqueue/v1"
	workflowv1 "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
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
		{"several arguments", newAction(&commonv1.Payload{Data: []byte(`"acct-1"`)}, &commonv1.Payload{Data: []byte(`42`)}), `"acct-1"`, 1},
		{"binary argument", newAction(&commonv1.Payload{Data: []byte{0xff, 0xfe}}), "//4=", 1},
		{"several arguments, the first one binary", newAction(&commonv1.Payload{Data: []byte{0xff, 0xfe}}, &commonv1.Payload{Data: []byte(`42`)}), "//4=", 2},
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
