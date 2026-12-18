package provider_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	commonv1 "go.temporal.io/api/common/v1"
	schedulev1 "go.temporal.io/api/schedule/v1"
	sdkv1 "go.temporal.io/api/sdk/v1"
	taskqueuev1 "go.temporal.io/api/taskqueue/v1"
	workflowv1 "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/protobuf/types/known/durationpb"
)

func testAccScheduleWorkflowConfig(prefix, scheduleName, spec, workflow string) string {
	config := providerConfig
	dependsOn := ""
	if prefix != "" {
		for _, attributeType := range []string{"Keyword", "Int"} {
			config += fmt.Sprintf(`
resource "temporal_search_attribute" "%[2]s" {
  namespace = "default"
  name      = "%[1]s%[2]s"
  type      = "%[2]s"
}
`, prefix, attributeType)
		}
		dependsOn = `
  depends_on = [
    temporal_search_attribute.Keyword,
    temporal_search_attribute.Int,
  ]
`
	}

	return config + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    intervals = [{ every = "24h" }]
%s
  }

  state = {
    paused = true
  }

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-options"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
%s
    }
  }
%s}
`, scheduleName, spec, workflow, dependsOn)
}

func testAccScheduleWorkflow(client workflowservice.WorkflowServiceClient, scheduleName string) (*workflowv1.NewWorkflowExecutionInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	describeResp, err := client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{Namespace: "default", ScheduleId: scheduleName})
	if err != nil {
		return nil, err
	}
	workflow := describeResp.GetSchedule().GetAction().GetStartWorkflow()
	if workflow == nil {
		return nil, errors.New("the schedule has no workflow action")
	}

	return workflow, nil
}

func testAccCheckScheduleWorkflow(client workflowservice.WorkflowServiceClient, scheduleName string, check func(*workflowv1.NewWorkflowExecutionInfo) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		workflow, err := testAccScheduleWorkflow(client, scheduleName)
		if err != nil {
			return err
		}

		return check(workflow)
	}
}

// The values have to arrive byte for byte, each one as a JSON payload.
func testAccCheckPayloads(what string, got map[string]*commonv1.Payload, want map[string]string) error {
	if len(got) != len(want) {
		return fmt.Errorf("%s on the server: got %d values, want %d: %v", what, len(got), len(want), got)
	}
	for key, value := range want {
		payload, found := got[key]
		if !found || string(payload.GetData()) != value || string(payload.GetMetadata()["encoding"]) != "json/plain" {
			return fmt.Errorf("%s %s on the server: got %v, want %s as json/plain", what, key, payload, value)
		}
	}

	return nil
}

func testAccCheckInputs(got *commonv1.Payloads, want ...string) error {
	payloads := got.GetPayloads()
	if len(payloads) != len(want) {
		return fmt.Errorf("workflow arguments on the server: got %d, want %d: %v", len(payloads), len(want), payloads)
	}
	for i, value := range want {
		if string(payloads[i].GetData()) != value || string(payloads[i].GetMetadata()["encoding"]) != "json/plain" {
			return fmt.Errorf("workflow argument %d on the server: got %v, want %s as json/plain", i, payloads[i], value)
		}
	}

	return nil
}

func TestAccScheduleResource_WorkflowOptions(t *testing.T) {
	prefix := "TfAcc" + acctest.RandStringFromCharSet(6, acctest.CharSetAlpha)
	scheduleName := "provider-test-options-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	keyword, number := prefix+"Keyword", prefix+"Int"

	everything := fmt.Sprintf(`
      inputs = [jsonencode("acct-1"), "{ \"limit\":  42 }"]

      retry_policy = {
        initial_interval          = "1m30s"
        backoff_coefficient       = 1.5
        maximum_interval          = "1h"
        maximum_attempts          = 5
        non_retryable_error_types = ["Fatal", "Denied"]
      }

      memo = {
        team   = jsonencode("a<b")
        limits = "{ \"daily\":  9007199254740993 }"
      }

      search_attributes = {
        %s = jsonencode("a<b")
        %s = "9007199254740993"
      }

      static_summary = "Nightly <report>"
      static_details = "Line one\nLine \"two\""
`, keyword, number)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccScheduleWorkflowConfig(prefix, scheduleName, "", everything),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.input"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.inputs.#", "2"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.inputs.0", `"acct-1"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.inputs.1", `{ "limit":  42 }`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.initial_interval", "1m30s"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.backoff_coefficient", "1.5"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.maximum_interval", "1h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.maximum_attempts", "5"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.non_retryable_error_types.#", "2"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.non_retryable_error_types.1", "Denied"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.memo.%", "2"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.memo.team", `"a\u003cb"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.memo.limits", `{ "daily":  9007199254740993 }`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.search_attributes.%", "2"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.search_attributes."+keyword, `"a\u003cb"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.search_attributes."+number, "9007199254740993"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.static_summary", "Nightly <report>"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.static_details", "Line one\nLine \"two\""),
					testAccCheckScheduleWorkflow(client, scheduleName, func(workflow *workflowv1.NewWorkflowExecutionInfo) error {
						if err := testAccCheckInputs(workflow.GetInput(), `"acct-1"`, `{ "limit":  42 }`); err != nil {
							return err
						}
						policy := workflow.GetRetryPolicy()
						if policy.GetInitialInterval().AsDuration() != 90*time.Second || policy.GetBackoffCoefficient() != 1.5 ||
							policy.GetMaximumInterval().AsDuration() != time.Hour || policy.GetMaximumAttempts() != 5 ||
							len(policy.GetNonRetryableErrorTypes()) != 2 || policy.GetNonRetryableErrorTypes()[0] != "Fatal" {
							return fmt.Errorf("retry policy on the server: %v", policy)
						}
						if err := testAccCheckPayloads("memo", workflow.GetMemo().GetFields(), map[string]string{
							"team": `"a\u003cb"`, "limits": `{ "daily":  9007199254740993 }`,
						}); err != nil {
							return err
						}
						if err := testAccCheckPayloads("search attribute", workflow.GetSearchAttributes().GetIndexedFields(), map[string]string{
							keyword: `"a\u003cb"`, number: `9007199254740993`,
						}); err != nil {
							return err
						}

						return testAccCheckPayloads("user metadata", map[string]*commonv1.Payload{
							"summary": workflow.GetUserMetadata().GetSummary(), "details": workflow.GetUserMetadata().GetDetails(),
						}, map[string]string{
							"summary": `"Nightly \u003creport\u003e"`, "details": `"Line one\nLine \"two\""`,
						})
					}),
				),
			},
			{
				RefreshState: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.initial_interval", "1m30s"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.memo.limits", `{ "daily":  9007199254740993 }`),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.input"),
				),
			},
			{
				ResourceName:                         "temporal_schedule.test",
				ImportState:                          true,
				ImportStateId:                        "default:" + scheduleName,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "schedule_id",
				// The server returns the interval in its own spelling, 90s.
				ImportStateVerifyIgnore: []string{"action.workflow.retry_policy.initial_interval"},
			},
			{
				Config: testAccScheduleWorkflowConfig(prefix, scheduleName, "", fmt.Sprintf(`
      input = jsonencode("only one")

      retry_policy = {
        maximum_attempts = 3
      }

      memo = {
        team = jsonencode("billing")
      }

      search_attributes = {
        %s = jsonencode("other")
      }

      static_summary = "Changed"
`, keyword)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.input", `"only one"`),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.inputs.#"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.maximum_attempts", "3"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.initial_interval"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.backoff_coefficient"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.non_retryable_error_types.#"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.memo.%", "1"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.search_attributes.%", "1"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.static_summary", "Changed"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.static_details"),
					testAccCheckScheduleWorkflow(client, scheduleName, func(workflow *workflowv1.NewWorkflowExecutionInfo) error {
						if err := testAccCheckInputs(workflow.GetInput(), `"only one"`); err != nil {
							return err
						}
						policy := workflow.GetRetryPolicy()
						if policy.GetMaximumAttempts() != 3 || policy.GetInitialInterval() != nil || policy.GetMaximumInterval() != nil ||
							policy.GetBackoffCoefficient() != 0 || len(policy.GetNonRetryableErrorTypes()) != 0 {
							return fmt.Errorf("retry policy on the server: %v", policy)
						}
						if err := testAccCheckPayloads("memo", workflow.GetMemo().GetFields(), map[string]string{"team": `"billing"`}); err != nil {
							return err
						}
						if err := testAccCheckPayloads("search attribute", workflow.GetSearchAttributes().GetIndexedFields(), map[string]string{keyword: `"other"`}); err != nil {
							return err
						}
						if workflow.GetUserMetadata().GetDetails() != nil || string(workflow.GetUserMetadata().GetSummary().GetData()) != `"Changed"` {
							return fmt.Errorf("user metadata on the server: %v", workflow.GetUserMetadata())
						}

						return nil
					}),
				),
			},
			{
				Config: testAccScheduleWorkflowConfig(prefix, scheduleName, "", `
      retry_policy = {}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.%", "5"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.maximum_attempts"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.input"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.memo.%"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.search_attributes.%"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.static_summary"),
					testAccCheckScheduleWorkflow(client, scheduleName, func(workflow *workflowv1.NewWorkflowExecutionInfo) error {
						if workflow.GetRetryPolicy() == nil || workflow.GetRetryPolicy().GetMaximumAttempts() != 0 {
							return fmt.Errorf("expected an empty retry policy on the server, got %v", workflow.RetryPolicy)
						}
						if len(workflow.GetInput().GetPayloads()) != 0 || len(workflow.GetMemo().GetFields()) != 0 ||
							len(workflow.GetSearchAttributes().GetIndexedFields()) != 0 || workflow.GetUserMetadata() != nil {
							return fmt.Errorf("the removed options are still on the server: %v", workflow)
						}

						return nil
					}),
				),
			},
			{
				Config: testAccScheduleWorkflowConfig(prefix, scheduleName, "", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.%"),
					testAccCheckScheduleWorkflow(client, scheduleName, func(workflow *workflowv1.NewWorkflowExecutionInfo) error {
						if workflow.GetRetryPolicy() != nil {
							return fmt.Errorf("the retry policy is still on the server: %v", workflow.GetRetryPolicy())
						}

						return nil
					}),
				),
			},
		},
	})
}

func TestAccScheduleResource_WorkflowOptionsChangedOutsideTerraform(t *testing.T) {
	scheduleName := "provider-test-options-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	config := testAccScheduleWorkflowConfig("", scheduleName, "", `
      inputs = [jsonencode("acct-1"), jsonencode(42)]

      retry_policy = {
        initial_interval = "1m30s"
        maximum_attempts = 5
      }

      memo = {
        team = jsonencode("payments")
      }

      static_summary = "Nightly report"
`)
	checkRestored := testAccCheckScheduleWorkflow(client, scheduleName, func(workflow *workflowv1.NewWorkflowExecutionInfo) error {
		if err := testAccCheckInputs(workflow.GetInput(), `"acct-1"`, `42`); err != nil {
			return err
		}
		if err := testAccCheckPayloads("memo", workflow.GetMemo().GetFields(), map[string]string{"team": `"payments"`}); err != nil {
			return err
		}
		policy := workflow.GetRetryPolicy()
		if policy.GetInitialInterval().AsDuration() != 90*time.Second || policy.GetMaximumAttempts() != 5 || policy.GetBackoffCoefficient() != 0 {
			return fmt.Errorf("retry policy on the server: %v", policy)
		}
		if string(workflow.GetUserMetadata().GetSummary().GetData()) != `"Nightly report"` || workflow.GetUserMetadata().GetDetails() != nil {
			return fmt.Errorf("user metadata on the server: %v", workflow.GetUserMetadata())
		}

		return nil
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  checkRestored,
			},
			{
				PreConfig: func() {
					err := testAccUpdateSchedule(client, scheduleName, func(schedule *schedulev1.Schedule) {
						workflow := schedule.GetAction().GetStartWorkflow()
						workflow.Input.Payloads[1] = testAccJSONPayload(`43`)
						workflow.RetryPolicy.MaximumAttempts = 9
						workflow.RetryPolicy.BackoffCoefficient = 3
						workflow.Memo.Fields["team"] = testAccJSONPayload(`{"name":"other"}`)
						workflow.Memo.Fields["added"] = testAccJSONPayload(`true`)
						workflow.UserMetadata.Summary = testAccJSONPayload(`"Changed"`)
						workflow.UserMetadata.Details = testAccJSONPayload(`"Added"`)
					})
					if err != nil {
						t.Fatal(err)
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.inputs.1", "43"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.initial_interval", "1m30s"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.maximum_attempts", "9"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.backoff_coefficient", "3"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.memo.%", "2"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.memo.team", `{"name":"other"}`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.memo.added", "true"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.static_summary", "Changed"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.static_details", "Added"),
				),
			},
			{
				Config: config,
				Check:  checkRestored,
			},
			{
				PreConfig: func() {
					err := testAccUpdateSchedule(client, scheduleName, func(schedule *schedulev1.Schedule) {
						workflow := schedule.GetAction().GetStartWorkflow()
						workflow.Input = nil
						workflow.RetryPolicy = nil
						workflow.Memo = nil
						workflow.UserMetadata = nil
					})
					if err != nil {
						t.Fatal(err)
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.inputs.#"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.input"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.%"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.memo.%"),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.static_summary"),
				),
			},
			{
				Config: config,
				Check:  checkRestored,
			},
		},
	})
}

func TestAccScheduleResource_WorkflowOptionsSetOutsideTerraform(t *testing.T) {
	scheduleName := "provider-test-options-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	withInput := testAccScheduleWorkflowConfig("", scheduleName, "", `
      input = jsonencode("one")
`)
	withoutInput := testAccScheduleWorkflowConfig("", scheduleName, "", "")
	setOptions := func() {
		err := testAccUpdateSchedule(client, scheduleName, func(schedule *schedulev1.Schedule) {
			workflow := schedule.GetAction().GetStartWorkflow()
			workflow.Input = &commonv1.Payloads{Payloads: []*commonv1.Payload{testAccJSONPayload(`"one"`), testAccJSONPayload(`"two"`)}}
			workflow.RetryPolicy = &commonv1.RetryPolicy{MaximumAttempts: 4, InitialInterval: durationpb.New(1500 * time.Millisecond)}
			workflow.Memo = &commonv1.Memo{Fields: map[string]*commonv1.Payload{"team": testAccJSONPayload(`"payments"`)}}
			workflow.UserMetadata = &sdkv1.UserMetadata{Details: testAccJSONPayload(`"Set outside"`)}
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	checkOptionsInState := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.maximum_attempts", "4"),
		resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.initial_interval", "1.5s"),
		resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.memo.team", `"payments"`),
		resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.static_details", "Set outside"),
		resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.static_summary"),
	)
	checkRemoved := func(arguments ...string) resource.TestCheckFunc {
		return testAccCheckScheduleWorkflow(client, scheduleName, func(workflow *workflowv1.NewWorkflowExecutionInfo) error {
			if workflow.GetRetryPolicy() != nil || workflow.GetMemo() != nil || workflow.GetUserMetadata() != nil {
				return fmt.Errorf("options that are not in the configuration are still on the server: %v", workflow)
			}

			return testAccCheckInputs(workflow.GetInput(), arguments...)
		})
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: withInput,
			},
			{
				// The configuration uses input, so state keeps the first argument there.
				PreConfig:          setOptions,
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkOptionsInState,
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.input", `"one"`),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.inputs.#"),
				),
			},
			{
				Config: withInput,
				Check:  checkRemoved(`"one"`),
			},
			{
				Config: withoutInput,
				Check:  checkRemoved(),
			},
			{
				// The configuration has no input, so state shows all arguments.
				PreConfig:          setOptions,
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkOptionsInState,
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "action.workflow.input"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.inputs.#", "2"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.inputs.1", `"two"`),
				),
			},
			{
				Config: withoutInput,
				Check:  checkRemoved(),
			},
		},
	})
}

func TestAccScheduleResource_ImportedWorkflowOptions(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test")
	}
	scheduleName := "provider-test-options-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	testAccCreateSchedule(t, &workflowservice.CreateScheduleRequest{
		Namespace:  "default",
		ScheduleId: scheduleName,
		Schedule: &schedulev1.Schedule{
			Spec: &schedulev1.ScheduleSpec{
				Interval:     []*schedulev1.IntervalSpec{{Interval: durationpb.New(24 * time.Hour)}},
				TimezoneName: "UTC",
			},
			State:    &schedulev1.ScheduleState{Paused: true},
			Policies: &schedulev1.SchedulePolicies{CatchupWindow: durationpb.New(5 * time.Minute)},
			Action: &schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{
				StartWorkflow: &workflowv1.NewWorkflowExecutionInfo{
					WorkflowId:   "test-workflow-options",
					WorkflowType: &commonv1.WorkflowType{Name: "TestWorkflow"},
					TaskQueue:    &taskqueuev1.TaskQueue{Name: "test-queue"},
					Input:        &commonv1.Payloads{Payloads: []*commonv1.Payload{testAccJSONPayload(`"one"`), testAccJSONPayload(`2`)}},
					RetryPolicy: &commonv1.RetryPolicy{
						InitialInterval:        durationpb.New(90 * time.Second),
						BackoffCoefficient:     2,
						MaximumInterval:        durationpb.New(time.Hour),
						MaximumAttempts:        5,
						NonRetryableErrorTypes: []string{"Fatal"},
					},
					Memo:         &commonv1.Memo{Fields: map[string]*commonv1.Payload{"team": testAccJSONPayload(`"payments"`)}},
					UserMetadata: &sdkv1.UserMetadata{Summary: testAccJSONPayload(`"Nightly report"`), Details: testAccJSONPayload(`"Line one\nLine two"`)},
				},
			}},
		},
	})
	config := testAccScheduleWorkflowConfig("", scheduleName, "", `
      inputs = [jsonencode("one"), jsonencode(2)]

      retry_policy = {
        initial_interval          = "90s"
        backoff_coefficient       = 2
        maximum_interval          = "1h"
        maximum_attempts          = 5
        non_retryable_error_types = ["Fatal"]
      }

      memo = {
        team = jsonencode("payments")
      }

      static_summary = "Nightly report"
      static_details = "Line one\nLine two"
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "temporal_schedule.test",
				ImportState:        true,
				ImportStateId:      "default:" + scheduleName,
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected one imported resource, got %d", len(states))
					}
					for attribute, want := range map[string]string{
						"action.workflow.inputs.#":                                 "2",
						"action.workflow.inputs.1":                                 "2",
						"action.workflow.retry_policy.initial_interval":            "90s",
						"action.workflow.retry_policy.backoff_coefficient":         "2",
						"action.workflow.retry_policy.maximum_attempts":            "5",
						"action.workflow.retry_policy.non_retryable_error_types.0": "Fatal",
						"action.workflow.memo.team":                                `"payments"`,
						"action.workflow.static_summary":                           "Nightly report",
						"action.workflow.static_details":                           "Line one\nLine two",
					} {
						if got := states[0].Attributes[attribute]; got != want {
							return fmt.Errorf("imported %s: got %q, want %q", attribute, got, want)
						}
					}
					if input, found := states[0].Attributes["action.workflow.input"]; found {
						return fmt.Errorf("a schedule with several arguments is imported with input %q", input)
					}

					return nil
				},
			},
			{
				// The configuration matches the schedule, so nothing changes on the server.
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("temporal_schedule.test", plancheck.ResourceActionNoop)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.retry_policy.initial_interval", "90s"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.inputs.#", "2"),
				),
			},
		},
	})
}

func TestAccScheduleResource_InvalidWorkflowOptions(t *testing.T) {
	cases := map[string]struct{ spec, workflow, problem string }{
		"backoff below one":             {"", `retry_policy = { backoff_coefficient = 0.5 }`, `must\s+be\s+at\s+least\s+1`},
		"no attempts":                   {"", `retry_policy = { maximum_attempts = 0 }`, `must\s+be\s+between\s+1\s+and`},
		"negative attempts":             {"", `retry_policy = { maximum_attempts = -1 }`, `must\s+be\s+between\s+1\s+and`},
		"interval of zero":              {"", `retry_policy = { initial_interval = "0s" }`, `is\s+not\s+greater\s+than\s+zero`},
		"negative interval":             {"", `retry_policy = { maximum_interval = "-1s" }`, `is\s+not\s+greater\s+than\s+zero`},
		"interval that is no duration":  {"", `retry_policy = { initial_interval = "soon" }`, `is\s+not\s+a\s+duration`},
		"maximum below initial":         {"", `retry_policy = { initial_interval = "10s", maximum_interval = "1s" }`, `is\s+less\s+than\s+initial_interval`},
		"no error types":                {"", `retry_policy = { non_retryable_error_types = [] }`, `at\s+least\s+1\s+elements`},
		"null error type":               {"", `retry_policy = { non_retryable_error_types = [null] }`, `(?i)null\s+value`},
		"memo that is not JSON":         {"", `memo = { team = "payments" }`, `is\s+not\s+JSON`},
		"null memo value":               {"", `memo = { team = null }`, `A\s+null\s+value\s+is\s+not\s+JSON`},
		"empty memo":                    {"", `memo = {}`, `at\s+least\s+1\s+elements`},
		"search attribute not JSON":     {"", `search_attributes = { Team = "payments" }`, `is\s+not\s+JSON`},
		"search attribute object":       {"", `search_attributes = { Team = jsonencode({ a = 1 }) }`, `has\s+to\s+be\s+a\s+string`},
		"search attribute JSON null":    {"", `search_attributes = { Team = jsonencode(null) }`, `has\s+to\s+be\s+a\s+string`},
		"search attribute of two types": {"", `search_attributes = { Team = jsonencode(["a", 1]) }`, `of\s+one\s+type`},
		"empty search attributes":       {"", `search_attributes = {}`, `at\s+least\s+1\s+elements`},
		"input and inputs":              {"", "input = jsonencode(1)\n      inputs = [jsonencode(1), jsonencode(2)]", `"action\.workflow\.input"\s+cannot\s+be\s+specified\s+when\s+"action\.workflow\.inputs"`},
		"no inputs":                     {"", `inputs = []`, `at\s+least\s+1\s+elements`},
		"input that is not JSON":        {"", `inputs = ["acct-1"]`, `is\s+not\s+JSON`},
		"null input":                    {"", `inputs = [null]`, `A\s+null\s+value\s+is\s+not\s+JSON`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      testAccScheduleWorkflowConfig("", "provider-test-options-invalid", "    "+c.spec, "      "+c.workflow),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(c.problem),
					},
				},
			})
		})
	}
}

// The schedule is triggered once, and the workflow that it starts has to carry the options.
func TestAccScheduleResource_WorkflowOptionsReachTheWorkflow(t *testing.T) {
	prefix := "TfAcc" + acctest.RandStringFromCharSet(6, acctest.CharSetAlpha)
	scheduleName := "provider-test-options-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	keyword, number := prefix+"Keyword", prefix+"Int"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccScheduleWorkflowConfig(prefix, scheduleName, "", fmt.Sprintf(`
      inputs = [jsonencode("acct-1"), jsonencode({ limit = 42 })]

      retry_policy = {
        initial_interval          = "2s"
        backoff_coefficient       = 1.5
        maximum_interval          = "1m"
        maximum_attempts          = 3
        non_retryable_error_types = ["Fatal"]
      }

      memo = {
        team = jsonencode({ name = "payments" })
      }

      search_attributes = {
        %s = jsonencode("billing")
        %s = 42
      }

      static_summary = "Nightly report"
      static_details = "Line one\nLine two"
`, keyword, number)),
				Check: func(*terraform.State) error {
					ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
					defer cancel()

					execution, err := testAccTriggerSchedule(ctx, client, scheduleName)
					if err != nil {
						return err
					}
					defer func() {
						_, _ = client.TerminateWorkflowExecution(ctx, &workflowservice.TerminateWorkflowExecutionRequest{
							Namespace: "default", WorkflowExecution: execution, Reason: "acceptance test",
						})
					}()

					described, err := client.DescribeWorkflowExecution(ctx, &workflowservice.DescribeWorkflowExecutionRequest{Namespace: "default", Execution: execution})
					if err != nil {
						return err
					}
					if err := testAccCheckPayloads("memo of the workflow", described.GetWorkflowExecutionInfo().GetMemo().GetFields(), map[string]string{
						"team": `{"name":"payments"}`,
					}); err != nil {
						return err
					}
					searchAttributes := described.GetWorkflowExecutionInfo().GetSearchAttributes().GetIndexedFields()
					if string(searchAttributes[keyword].GetData()) != `"billing"` || string(searchAttributes[number].GetData()) != `42` {
						return fmt.Errorf("search attributes of the workflow: %v", searchAttributes)
					}
					metadata := described.GetExecutionConfig().GetUserMetadata()
					if string(metadata.GetSummary().GetData()) != `"Nightly report"` || string(metadata.GetDetails().GetData()) != `"Line one\nLine two"` {
						return fmt.Errorf("user metadata of the workflow: %v", metadata)
					}

					history, err := client.GetWorkflowExecutionHistory(ctx, &workflowservice.GetWorkflowExecutionHistoryRequest{Namespace: "default", Execution: execution, MaximumPageSize: 1})
					if err != nil {
						return err
					}
					if len(history.GetHistory().GetEvents()) == 0 {
						return errors.New("the workflow has no history")
					}
					started := history.GetHistory().GetEvents()[0].GetWorkflowExecutionStartedEventAttributes()
					if err := testAccCheckInputs(started.GetInput(), `"acct-1"`, `{"limit":42}`); err != nil {
						return err
					}
					policy := started.GetRetryPolicy()
					if policy.GetInitialInterval().AsDuration() != 2*time.Second || policy.GetBackoffCoefficient() != 1.5 ||
						policy.GetMaximumInterval().AsDuration() != time.Minute || policy.GetMaximumAttempts() != 3 ||
						len(policy.GetNonRetryableErrorTypes()) != 1 || policy.GetNonRetryableErrorTypes()[0] != "Fatal" {
						return fmt.Errorf("retry policy of the workflow: %v", policy)
					}

					return nil
				},
			},
		},
	})
}

func testAccTriggerSchedule(ctx context.Context, client workflowservice.WorkflowServiceClient, scheduleName string) (*commonv1.WorkflowExecution, error) {
	_, err := client.PatchSchedule(ctx, &workflowservice.PatchScheduleRequest{
		Namespace:  "default",
		ScheduleId: scheduleName,
		RequestId:  scheduleName,
		Patch:      &schedulev1.SchedulePatch{TriggerImmediately: &schedulev1.TriggerImmediatelyRequest{}},
	})
	if err != nil {
		return nil, err
	}

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		describeResp, err := client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{Namespace: "default", ScheduleId: scheduleName})
		if err != nil {
			return nil, err
		}
		if actions := describeResp.GetInfo().GetRecentActions(); len(actions) > 0 {
			return actions[0].GetStartWorkflowResult(), nil
		}

		select {
		case <-ticker.C:
		case <-ctx.Done():
			return nil, fmt.Errorf("the schedule did not start a workflow: %w", ctx.Err())
		}
	}
}
