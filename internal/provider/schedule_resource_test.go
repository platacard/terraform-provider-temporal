package provider_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	commonv1 "go.temporal.io/api/common/v1"
	schedulev1 "go.temporal.io/api/schedule/v1"
	taskqueuev1 "go.temporal.io/api/taskqueue/v1"
	workflowv1 "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestAccScheduleResource_Basic(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"
  
  spec = {
    intervals = [{
      every = "24h"
      offset = "1h"
    }]
    time_zone = "America/New_York"
  }

  state = {
    paused = true
  }

  policy_config = {
    catchup_window = "10m"
    overlap_policy = "BufferOne"
  }
  
  action = {
    workflow = {
      workflow_id   = "test-workflow-1"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
      execution_timeout = "1h"
      run_timeout       = "30m"
      task_timeout      = "10s"
      input         = jsonencode({
        key    = "value"
        number = 123
      })
    }
  }
}
`, scheduleName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "schedule_id", scheduleName),
					resource.TestCheckResourceAttr("temporal_schedule.test", "namespace", "default"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.0.every", "24h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.0.offset", "1h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.time_zone", "America/New_York"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "state.paused", "true"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "policy_config.overlap_policy", "BufferOne"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.workflow_id", "test-workflow-1"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.workflow_type", "TestWorkflow"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.task_queue", "test-queue"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.input", `{"key":"value","number":123}`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.execution_timeout", "1h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.run_timeout", "30m"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.task_timeout", "10s"),
				),
			},
			{
				Config: providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"
  
  spec = {
    intervals = [{
      every = "12h"
    }]
    time_zone = "UTC"
  }

  state = {}

  policy_config = {
    catchup_window  = "5m"
    overlap_policy  = "Skip"
  }

  memo = {
    owner = "terraform"
  }

  action = {
    workflow = {
      workflow_id   = "test-workflow-1"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
      execution_timeout = "1h"
      run_timeout       = "30m"
      task_timeout      = "10s"
      input         = jsonencode({
        key    = "value"
        number = 123
      })
    }
  }
}
`, scheduleName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.0.every", "12h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.time_zone", "UTC"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "policy_config.catchup_window", "5m"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "policy_config.overlap_policy", "Skip"),
				),
			},
			{
				ResourceName:      "temporal_schedule.test",
				ImportState:       true,
				ImportStateVerify: false,
				ImportStateId:     fmt.Sprintf("default:%s", scheduleName),
			},
		},
	})
}

func TestAccScheduleResource_MultipleIntervals(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"
  
  spec = {
    intervals = [
      {
        every = "12h"
      },
      {
        every  = "24h"
        offset = "6h"
      }
    ]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-7"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.#", "2"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.0.every", "12h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.1.every", "24h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.1.offset", "6h"),
				),
			},
		},
	})
}

func TestAccScheduleResource_InvalidDuration(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"
  
  spec = {
    intervals = [{
      every = "invalid-duration"
    }]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-8"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName),
				ExpectError: regexp.MustCompile("Invalid Interval Duration"),
			},
		},
	})
}

func TestAccScheduleResource_InvalidOverlapPolicy(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "bad" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    intervals = [{ every = "1h" }]
  }
  state = {}
  policy_config = {
    overlap_policy = "Invalid"
  }

  action = {
    workflow = {
      workflow_id   = "wf-bad-policy"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName),
				ExpectError: regexp.MustCompile(`(?i)overlap_policy`),
			},
		},
	})
}

func TestAccScheduleResource_WholeDayDurations(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    intervals = [{
      every  = "168h"
      offset = "48h"
    }]
  }

  state = {}

  policy_config = {
    catchup_window = "72h"
  }

  action = {
    workflow = {
      workflow_id       = "test-workflow-days"
      workflow_type     = "TestWorkflow"
      task_queue        = "test-queue"
      execution_timeout = "48h"
    }
  }
}
`, scheduleName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				RefreshState: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.0.every", "168h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.0.offset", "48h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "policy_config.catchup_window", "72h"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.execution_timeout", "48h"),
				),
			},
		},
	})
}

func TestAccScheduleResource_SubSecondDurations(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    intervals = [{
      every = "1h"
    }]
    jitter = "500ms"
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-subsecond"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
      task_timeout  = "1.5s"
    }
  }
}
`, scheduleName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				RefreshState: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.jitter", "500ms"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "action.workflow.task_timeout", "1.5s"),
				),
			},
		},
	})
}

func TestAccScheduleResource_EquivalentValues(t *testing.T) {
	cases := map[string]struct {
		spec     string
		policy   string
		workflow string
		checks   map[string]string
	}{
		"duration spellings": {
			spec: `
    intervals = [{
      every  = "1h30m"
      offset = "1m30s"
    }]
    jitter = "1m30s"`,
			policy: `catchup_window = "1h30m"`,
			workflow: `
      execution_timeout = "1h30m"
      run_timeout       = "90m"
      task_timeout      = "1m30s"`,
			checks: map[string]string{
				"spec.intervals.0.every":            "1h30m",
				"spec.intervals.0.offset":           "1m30s",
				"spec.jitter":                       "1m30s",
				"policy_config.catchup_window":      "1h30m",
				"action.workflow.execution_timeout": "1h30m",
				"action.workflow.run_timeout":       "90m",
				"action.workflow.task_timeout":      "1m30s",
			},
		},
		"timestamp spellings": {
			spec: `
    intervals  = [{ every = "1h" }]
    start_time = "2030-01-01T02:00:00+02:00"
    end_time   = "2031-01-01T00:00:00.000Z"`,
			checks: map[string]string{
				"spec.start_time": "2030-01-01T02:00:00+02:00",
				"spec.end_time":   "2031-01-01T00:00:00.000Z",
			},
		},
		"calendar defaults": {
			spec: `
    calendar_items = [{
      hour   = "9"
      minute = "30"
    }]`,
			checks: map[string]string{
				"spec.calendar_items.#":              "1",
				"spec.calendar_items.0.year":         "*",
				"spec.calendar_items.0.month":        "*",
				"spec.calendar_items.0.day_of_month": "*",
				"spec.calendar_items.0.day_of_week":  "0-6",
				"spec.calendar_items.0.hour":         "9",
				"spec.calendar_items.0.minute":       "30",
			},
		},
		"calendar names": {
			spec: `
    calendar_items = [{
      month       = "JAN,MAR"
      day_of_week = "MON-FRI"
      hour        = "9"
    }]`,
			checks: map[string]string{
				"spec.calendar_items.0.month":       "JAN,MAR",
				"spec.calendar_items.0.day_of_week": "MON-FRI",
			},
		},
		"cron items": {
			spec: `
    cron_items = ["15 8 * * MON-FRI"]`,
			checks: map[string]string{
				"spec.cron_items.#":     "1",
				"spec.cron_items.0":     "15 8 * * MON-FRI",
				"spec.calendar_items.#": "0",
			},
		},
		"cron, calendar and interval together": {
			spec: `
    cron_items     = ["15 8 * * *", "@every 2h"]
    calendar_items = [{ hour = "3" }]
    intervals      = [{ every = "1h30m" }]`,
			checks: map[string]string{
				"spec.cron_items.#":      "2",
				"spec.cron_items.1":      "@every 2h",
				"spec.calendar_items.#":  "1",
				"spec.intervals.#":       "1",
				"spec.intervals.0.every": "1h30m",
			},
		},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
			config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {%s
  }

  state = {}

  policy_config = {
    %s
  }

  action = {
    workflow = {
      workflow_id   = "test-workflow-equivalent"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"%s
    }
  }
}
`, scheduleName, c.spec, c.policy, c.workflow)

			checks := make([]resource.TestCheckFunc, 0, len(c.checks))
			for attribute, value := range c.checks {
				checks = append(checks, resource.TestCheckResourceAttr("temporal_schedule.test", attribute, value))
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config,
					},
					{
						RefreshState: true,
						Check:        resource.ComposeAggregateTestCheckFunc(checks...),
					},
				},
			})
		})
	}
}

func TestAccScheduleResource_ChangedOutsideTerraform(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    cron_items = ["15 8 * * *"]
    intervals  = [{ every = "1h30m" }]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-outside"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName)

	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					err := testAccUpdateSchedule(client, scheduleName, func(schedule *schedulev1.Schedule) {
						schedule.Spec = &schedulev1.ScheduleSpec{
							CronString: []string{"30 9 * * *"},
							Interval:   []*schedulev1.IntervalSpec{{Interval: durationpb.New(90 * time.Minute)}},
						}
					})
					if err != nil {
						t.Fatal(err)
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.calendar_items.#", "1"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.calendar_items.0.hour", "9"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.calendar_items.0.minute", "30"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.0.every", "1h30m"),
				),
			},
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.cron_items.0", "15 8 * * *"),
					func(*terraform.State) error {
						spec, err := testAccScheduleSpec(client, scheduleName)
						if err != nil {
							return err
						}
						calendars := spec.GetStructuredCalendar()
						if len(calendars) != 1 || len(calendars[0].GetHour()) != 1 || len(calendars[0].GetMinute()) != 1 ||
							calendars[0].GetHour()[0].GetStart() != 8 || calendars[0].GetMinute()[0].GetStart() != 15 {
							return fmt.Errorf("the schedule was not restored on the server: %v", calendars)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccScheduleResource_RevertedOutsideTerraform(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	config := func(every string) string {
		return providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    intervals = [{ every = "%s" }]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-reverted"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName, every)
	}
	every := func(interval time.Duration) func(*schedulev1.Schedule) {
		return func(schedule *schedulev1.Schedule) {
			schedule.Spec.Interval = []*schedulev1.IntervalSpec{{Interval: durationpb.New(interval)}}
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("1h"),
			},
			{
				PreConfig: func() {
					if err := testAccUpdateSchedule(client, scheduleName, every(2*time.Hour)); err != nil {
						t.Fatal(err)
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckResourceAttr("temporal_schedule.test", "spec.intervals.0.every", "2h"),
			},
			{
				PreConfig: func() {
					if err := testAccUpdateSchedule(client, scheduleName, every(time.Hour)); err != nil {
						t.Fatal(err)
					}
				},
				Config: config("2h"),
				Check: func(*terraform.State) error {
					spec, err := testAccScheduleSpec(client, scheduleName)
					if err != nil {
						return err
					}
					intervals := spec.GetInterval()
					if len(intervals) != 1 || intervals[0].GetInterval().AsDuration() != 2*time.Hour {
						return fmt.Errorf("the configured interval was not applied on the server: %v", intervals)
					}
					return nil
				},
			},
		},
	})
}

func testAccScheduleSpec(client workflowservice.WorkflowServiceClient, scheduleName string) (*schedulev1.ScheduleSpec, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	describeResp, err := client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{Namespace: "default", ScheduleId: scheduleName})
	return describeResp.GetSchedule().GetSpec(), err
}

func testAccUpdateSchedule(client workflowservice.WorkflowServiceClient, scheduleName string, change func(*schedulev1.Schedule)) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	describeResp, err := client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{Namespace: "default", ScheduleId: scheduleName})
	if err != nil {
		return err
	}
	schedule := describeResp.GetSchedule()
	change(schedule)
	_, err = client.UpdateSchedule(ctx, &workflowservice.UpdateScheduleRequest{Namespace: "default", ScheduleId: scheduleName, Schedule: schedule})
	return err
}

func TestAccScheduleResource_ImportedScheduleSettles(t *testing.T) {
	scheduleName := "provider-test-import-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    cron_items = ["15 8 * * *"]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-imported"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_, err := client.CreateSchedule(ctx, &workflowservice.CreateScheduleRequest{
						Namespace:  "default",
						ScheduleId: scheduleName,
						RequestId:  scheduleName,
						Schedule: &schedulev1.Schedule{
							Spec: &schedulev1.ScheduleSpec{CronString: []string{"15 8 * * *"}},
							Action: &schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{
								StartWorkflow: &workflowv1.NewWorkflowExecutionInfo{
									WorkflowId:   "test-workflow-imported",
									WorkflowType: &commonv1.WorkflowType{Name: "TestWorkflow"},
									TaskQueue:    &taskqueuev1.TaskQueue{Name: "test-queue"},
								},
							}},
						},
					})
					if err != nil {
						t.Fatal(err)
					}
				},
				Config:             config,
				ResourceName:       "temporal_schedule.test",
				ImportState:        true,
				ImportStateId:      "default:" + scheduleName,
				ImportStatePersist: true,
			},
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.cron_items.0", "15 8 * * *"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "policy_config.catchup_window", "5m"),
				),
			},
			{
				RefreshState: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.cron_items.#", "1"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "spec.calendar_items.#", "0"),
				),
			},
		},
	})
}

func TestAccScheduleResource_ImportedMemoValues(t *testing.T) {
	scheduleName := "provider-test-memo-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	jsonPayload := func(data string) *commonv1.Payload {
		return &commonv1.Payload{
			Metadata: map[string][]byte{"encoding": []byte("json/plain")},
			Data:     []byte(data),
		}
	}
	config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  memo = {
    text   = "plain"
    number = "42"
    object = jsonencode({ a = 1 })
  }

  spec = {
    cron_items = ["15 8 * * *"]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-memo"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					testAccCreateSchedule(t, &workflowservice.CreateScheduleRequest{
						Namespace:  "default",
						ScheduleId: scheduleName,
						Memo: &commonv1.Memo{Fields: map[string]*commonv1.Payload{
							"text":   jsonPayload(`"plain"`),
							"number": jsonPayload(`42`),
							"object": jsonPayload(`{"a":1}`),
						}},
						Schedule: &schedulev1.Schedule{
							Spec: &schedulev1.ScheduleSpec{CronString: []string{"15 8 * * *"}},
							Action: &schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{
								StartWorkflow: &workflowv1.NewWorkflowExecutionInfo{
									WorkflowId:   "test-workflow-memo",
									WorkflowType: &commonv1.WorkflowType{Name: "TestWorkflow"},
									TaskQueue:    &taskqueuev1.TaskQueue{Name: "test-queue"},
								},
							}},
						},
					})
				},
				Config:             config,
				ResourceName:       "temporal_schedule.test",
				ImportState:        true,
				ImportStateId:      "default:" + scheduleName,
				ImportStatePersist: true,
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("temporal_schedule.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "memo.%", "3"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "memo.text", "plain"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "memo.number", "42"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "memo.object", `{"a":1}`),
				),
			},
		},
	})
}

func TestAccScheduleResource_DeletedOutsideTerraform(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    intervals = [{ every = "1h" }]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-deleted"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					if err := testAccDeleteSchedule(context.Background(), client, scheduleName); err != nil {
						t.Fatal(err)
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              testAccCheckRemovedFromState("temporal_schedule.test"),
			},
			{
				Config: config,
				Check: func(*terraform.State) error {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_, err := client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{Namespace: "default", ScheduleId: scheduleName})
					if err != nil {
						return fmt.Errorf("the schedule was not created again: %w", err)
					}
					return nil
				},
			},
		},
	})
}

func TestAccScheduleResource_DestroyAlreadyDeleted(t *testing.T) {
	scheduleName := acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    intervals = [{ every = "1h" }]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-destroy"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				Config:  config,
				Destroy: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{testAccBeforeApply(func(ctx context.Context) error {
						return testAccDeleteSchedule(ctx, client, scheduleName)
					})},
				},
			},
		},
	})
}

func TestAccScheduleResource_AlreadyExists(t *testing.T) {
	scheduleName := "provider-test-exists-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  spec = {
    cron_items = ["15 8 * * *"]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-exists"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					testAccCreateSchedule(t, &workflowservice.CreateScheduleRequest{
						Namespace:  "default",
						ScheduleId: scheduleName,
						Schedule: &schedulev1.Schedule{
							Spec: &schedulev1.ScheduleSpec{CronString: []string{"15 8 * * *"}},
							Action: &schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{
								StartWorkflow: &workflowv1.NewWorkflowExecutionInfo{
									WorkflowId:   "test-workflow-exists",
									WorkflowType: &commonv1.WorkflowType{Name: "TestWorkflow"},
									TaskQueue:    &taskqueuev1.TaskQueue{Name: "test-queue"},
								},
							}},
						},
					})
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`A\s+schedule\s+with\s+ID\s+` + scheduleName + `\s+already\s+exists\s+in\s+namespace\s+default`),
			},
		},
	})
}

func TestAccScheduleResource_MemoRemovedOutsideTerraform(t *testing.T) {
	scheduleName := "provider-test-memo-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	config := providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"

  memo = {
    owner = "terraform"
  }

  spec = {
    cron_items = ["15 8 * * *"]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-memo"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, scheduleName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr("temporal_schedule.test", "memo.owner", "terraform"),
			},
			{
				PreConfig: func() {
					if err := testAccDeleteSchedule(context.Background(), client, scheduleName); err != nil {
						t.Fatal(err)
					}
					testAccCreateSchedule(t, &workflowservice.CreateScheduleRequest{
						Namespace:  "default",
						ScheduleId: scheduleName,
						Schedule: &schedulev1.Schedule{
							Spec: &schedulev1.ScheduleSpec{CronString: []string{"15 8 * * *"}},
							Action: &schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{
								StartWorkflow: &workflowv1.NewWorkflowExecutionInfo{
									WorkflowId:   "test-workflow-memo",
									WorkflowType: &commonv1.WorkflowType{Name: "TestWorkflow"},
									TaskQueue:    &taskqueuev1.TaskQueue{Name: "test-queue"},
								},
							}},
						},
					})
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckNoResourceAttr("temporal_schedule.test", "memo.%"),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("temporal_schedule.test", plancheck.ResourceActionReplace),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "memo.owner", "terraform"),
					func(*terraform.State) error {
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						describeResp, err := client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{Namespace: "default", ScheduleId: scheduleName})
						if err != nil {
							return err
						}
						if got := string(describeResp.GetMemo().GetFields()["owner"].GetData()); got != `"terraform"` {
							return fmt.Errorf("the memo was not restored on the server: got %q", got)
						}

						return nil
					},
				),
			},
		},
	})
}

func testAccDeleteSchedule(ctx context.Context, client workflowservice.WorkflowServiceClient, scheduleName string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := client.DeleteSchedule(ctx, &workflowservice.DeleteScheduleRequest{Namespace: "default", ScheduleId: scheduleName})
	return err
}

var testAccScheduleSearchAttributeTypes = []string{"Keyword", "Text", "Int", "Double", "Bool", "Datetime", "KeywordList"}

func testAccScheduleSearchAttributesConfig(prefix, scheduleName, notes, schedule string) string {
	config := providerConfig
	dependsOn := ""
	for _, attributeType := range testAccScheduleSearchAttributeTypes {
		config += fmt.Sprintf(`
resource "temporal_search_attribute" "%[2]s" {
  namespace = "default"
  name      = "%[1]s%[2]s"
  type      = "%[2]s"
}
`, prefix, attributeType)
		dependsOn += fmt.Sprintf("    temporal_search_attribute.%s,\n", attributeType)
	}
	if schedule == "" {
		return config
	}

	return config + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "%s"
  %s

  spec = {
    cron_items = ["15 8 * * *"]
  }

  state = {
    notes = %q
  }

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-search-attributes"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }

  depends_on = [
%s  ]
}
`, scheduleName, schedule, notes, dependsOn)
}

func testAccScheduleSearchAttributes(client workflowservice.WorkflowServiceClient, scheduleName string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	describeResp, err := client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{Namespace: "default", ScheduleId: scheduleName})
	if err != nil {
		return nil, err
	}

	values := map[string]string{}
	for name, payload := range describeResp.GetSearchAttributes().GetIndexedFields() {
		values[name] = string(payload.GetData())
	}

	return values, nil
}

// The server may encode a value again on an update, so the values are compared as JSON, not as text.
func testAccCheckScheduleSearchAttributes(client workflowservice.WorkflowServiceClient, scheduleName string, want map[string]string) resource.TestCheckFunc {
	decode := func(values map[string]string) (map[string]any, error) {
		decoded := map[string]any{}
		for name, value := range values {
			var v any
			if err := json.Unmarshal([]byte(value), &v); err != nil {
				return nil, fmt.Errorf("search attribute %s: %w", name, err)
			}
			decoded[name] = v
		}

		return decoded, nil
	}

	return func(*terraform.State) error {
		got, err := testAccScheduleSearchAttributes(client, scheduleName)
		if err != nil {
			return err
		}
		gotValues, err := decode(got)
		if err != nil {
			return err
		}
		wantValues, err := decode(want)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(gotValues, wantValues) {
			return fmt.Errorf("search attributes on the server: got %v, want %v", got, want)
		}

		return nil
	}
}

func testAccJSONPayload(data string) *commonv1.Payload {
	return &commonv1.Payload{
		Metadata: map[string][]byte{"encoding": []byte("json/plain")},
		Data:     []byte(data),
	}
}

func TestAccScheduleResource_SearchAttributes(t *testing.T) {
	prefix := "TfAcc" + acctest.RandStringFromCharSet(6, acctest.CharSetAlpha)
	scheduleName := "provider-test-sa-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	keyword, number, boolean, list := prefix+"Keyword", prefix+"Int", prefix+"Bool", prefix+"KeywordList"
	text, double, datetime := prefix+"Text", prefix+"Double", prefix+"Datetime"

	initialSearchAttributes := fmt.Sprintf(`
  search_attributes = {
    %s = jsonencode("billing")
    %s = jsonencode("monthly report")
    %s = 42
    %s = 1.5
    %s = true
    %s = jsonencode("2030-01-01T00:00:00Z")
    %s = "[ \"a\",  \"b\" ]"
  }`, keyword, text, number, double, boolean, datetime, list)
	initial := testAccScheduleSearchAttributesConfig(prefix, scheduleName, "", initialSearchAttributes)
	initialValues := map[string]string{
		keyword:  `"billing"`,
		text:     `"monthly report"`,
		number:   `42`,
		double:   `1.5`,
		boolean:  `true`,
		datetime: `"2030-01-01T00:00:00Z"`,
		list:     `[ "a",  "b" ]`,
	}
	changed := testAccScheduleSearchAttributesConfig(prefix, scheduleName, "updated", fmt.Sprintf(`
  search_attributes = {
    %s = "\"a<b\""
    %s = 42
    %s = "1.50"
    %s = "[ \"c\",  \"d\" ]"
  }`, keyword, number, double, list))
	changedValues := map[string]string{keyword: `"a<b"`, number: `42`, double: `1.50`, list: `[ "c",  "d" ]`}
	updated := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction("temporal_schedule.test", plancheck.ResourceActionUpdate),
		},
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: initial,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes.%", "7"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+keyword, `"billing"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+text, `"monthly report"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+number, `42`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+double, `1.5`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+boolean, `true`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+datetime, `"2030-01-01T00:00:00Z"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+list, `[ "a",  "b" ]`),
					testAccCheckScheduleSearchAttributes(client, scheduleName, initialValues),
				),
			},
			{
				Config:           testAccScheduleSearchAttributesConfig(prefix, scheduleName, "updated", initialSearchAttributes),
				ConfigPlanChecks: updated,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "state.notes", "updated"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes.%", "7"),
					func(*terraform.State) error {
						got, err := testAccScheduleSearchAttributes(client, scheduleName)
						if err != nil {
							return err
						}
						if !maps.Equal(got, initialValues) {
							return fmt.Errorf("an update of another attribute changed the search attributes: got %v, want %v", got, initialValues)
						}

						return nil
					},
				),
			},
			{
				Config:           changed,
				ConfigPlanChecks: updated,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes.%", "4"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+keyword, `"a<b"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+double, `1.50`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+list, `[ "c",  "d" ]`),
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "search_attributes."+boolean),
					testAccCheckScheduleSearchAttributes(client, scheduleName, changedValues),
				),
			},
			{
				RefreshState: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+keyword, `"a<b"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+double, `1.50`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+list, `[ "c",  "d" ]`),
				),
			},
			{
				PreConfig: func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					describeResp, err := client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{Namespace: "default", ScheduleId: scheduleName})
					if err != nil {
						t.Fatal(err)
					}
					_, err = client.UpdateSchedule(ctx, &workflowservice.UpdateScheduleRequest{
						Namespace:  "default",
						ScheduleId: scheduleName,
						Schedule:   describeResp.GetSchedule(),
						SearchAttributes: &commonv1.SearchAttributes{IndexedFields: map[string]*commonv1.Payload{
							keyword: testAccJSONPayload(`"outside"`),
						}},
					})
					if err != nil {
						t.Fatal(err)
					}
					for {
						got, err := testAccScheduleSearchAttributes(client, scheduleName)
						if err != nil {
							t.Fatal(err)
						}
						if maps.Equal(got, map[string]string{keyword: `"outside"`}) {
							return
						}
						select {
						case <-ctx.Done():
							t.Fatalf("the change made outside Terraform is not visible: %v", got)
						case <-time.After(100 * time.Millisecond):
						}
					}
				},
				Config:           changed,
				ConfigPlanChecks: updated,
				Check:            testAccCheckScheduleSearchAttributes(client, scheduleName, changedValues),
			},
			{
				Config: testAccScheduleSearchAttributesConfig(prefix, scheduleName, "updated", " "),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes.%", "4"),
					testAccCheckScheduleSearchAttributes(client, scheduleName, changedValues),
				),
			},
			{
				Config:           testAccScheduleSearchAttributesConfig(prefix, scheduleName, "updated", "search_attributes = {}"),
				ConfigPlanChecks: updated,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes.%", "0"),
					testAccCheckScheduleSearchAttributes(client, scheduleName, map[string]string{}),
				),
			},
			{
				Config: testAccScheduleSearchAttributesConfig(prefix, scheduleName, "updated", "search_attributes = {}"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccScheduleResource_SearchAttributesSetOutsideTerraform(t *testing.T) {
	prefix := "TfAcc" + acctest.RandStringFromCharSet(6, acctest.CharSetAlpha)
	scheduleName := "provider-test-sa-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	keyword, number := prefix+"Keyword", prefix+"Int"
	values := map[string]string{keyword: `"billing"`, number: `7`}
	config := testAccScheduleSearchAttributesConfig(prefix, scheduleName, "", " ")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccScheduleSearchAttributesConfig(prefix, scheduleName, "", ""),
			},
			{
				PreConfig: func() {
					testAccCreateSchedule(t, &workflowservice.CreateScheduleRequest{
						Namespace:  "default",
						ScheduleId: scheduleName,
						SearchAttributes: &commonv1.SearchAttributes{IndexedFields: map[string]*commonv1.Payload{
							keyword: testAccJSONPayload(`"billing"`),
							number:  testAccJSONPayload(`7`),
						}},
						Schedule: &schedulev1.Schedule{
							Spec: &schedulev1.ScheduleSpec{CronString: []string{"15 8 * * *"}},
							Action: &schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{
								StartWorkflow: &workflowv1.NewWorkflowExecutionInfo{
									WorkflowId:   "test-workflow-search-attributes",
									WorkflowType: &commonv1.WorkflowType{Name: "TestWorkflow"},
									TaskQueue:    &taskqueuev1.TaskQueue{Name: "test-queue"},
								},
							}},
						},
					})
				},
				Config:             config,
				ResourceName:       "temporal_schedule.test",
				ImportState:        true,
				ImportStateId:      "default:" + scheduleName,
				ImportStatePersist: true,
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("temporal_schedule.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes.%", "2"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+keyword, `"billing"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+number, `7`),
					testAccCheckScheduleSearchAttributes(client, scheduleName, values),
				),
			},
			{
				Config: testAccScheduleSearchAttributesConfig(prefix, scheduleName, "", `memo = { owner = "terraform" }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("temporal_schedule.test", plancheck.ResourceActionReplace),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("temporal_schedule.test", "search_attributes.%"),
					testAccCheckScheduleSearchAttributes(client, scheduleName, map[string]string{}),
				),
			},
		},
	})
}

func TestAccScheduleResource_SearchAttributesInAnotherSpelling(t *testing.T) {
	prefix := "TfAcc" + acctest.RandStringFromCharSet(6, acctest.CharSetAlpha)
	scheduleName := "provider-test-sa-" + acctest.RandStringFromCharSet(10, acctest.CharSetAlphaNum)
	client := workflowservice.NewWorkflowServiceClient(testAccTemporalConn(t))
	keyword, double, list := prefix+"Keyword", prefix+"Double", prefix+"KeywordList"
	onServer := map[string]string{keyword: `"billin\u0067"`, double: `1.50`, list: `[ "a",  "b" ]`}
	config := func(notes, doubleValue string) string {
		return testAccScheduleSearchAttributesConfig(prefix, scheduleName, notes, fmt.Sprintf(`
  search_attributes = {
    %s = jsonencode("billing")
    %s = %s
    %s = jsonencode(["a", "b"])
  }`, keyword, double, doubleValue, list))
	}
	unchanged := func(*terraform.State) error {
		got, err := testAccScheduleSearchAttributes(client, scheduleName)
		if err != nil {
			return err
		}
		if !maps.Equal(got, onServer) {
			return fmt.Errorf("the search attributes were sent again: got %v, want %v", got, onServer)
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccScheduleSearchAttributesConfig(prefix, scheduleName, "", ""),
			},
			{
				PreConfig: func() {
					testAccCreateSchedule(t, &workflowservice.CreateScheduleRequest{
						Namespace:  "default",
						ScheduleId: scheduleName,
						SearchAttributes: &commonv1.SearchAttributes{IndexedFields: map[string]*commonv1.Payload{
							keyword: testAccJSONPayload(onServer[keyword]),
							double:  testAccJSONPayload(onServer[double]),
							list:    testAccJSONPayload(onServer[list]),
						}},
						Schedule: &schedulev1.Schedule{
							Spec: &schedulev1.ScheduleSpec{CronString: []string{"15 8 * * *"}},
							Action: &schedulev1.ScheduleAction{Action: &schedulev1.ScheduleAction_StartWorkflow{
								StartWorkflow: &workflowv1.NewWorkflowExecutionInfo{
									WorkflowId:   "test-workflow-search-attributes",
									WorkflowType: &commonv1.WorkflowType{Name: "TestWorkflow"},
									TaskQueue:    &taskqueuev1.TaskQueue{Name: "test-queue"},
								},
							}},
						},
					})
				},
				Config:             config("", "1.5"),
				ResourceName:       "temporal_schedule.test",
				ImportState:        true,
				ImportStateId:      "default:" + scheduleName,
				ImportStatePersist: true,
			},
			{
				Config: config("", "1.5"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+keyword, onServer[keyword]),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+double, onServer[double]),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+list, onServer[list]),
					unchanged,
				),
			},
			{
				Config: config("", `"1.500"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: config("updated", "1.5"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("temporal_schedule.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "state.notes", "updated"),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+list, onServer[list]),
					unchanged,
				),
			},
			{
				Config: config("updated", "2.5"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("temporal_schedule.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+keyword, `"billing"`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+double, `2.5`),
					resource.TestCheckResourceAttr("temporal_schedule.test", "search_attributes."+list, `["a","b"]`),
					testAccCheckScheduleSearchAttributes(client, scheduleName, map[string]string{keyword: `"billing"`, double: `2.5`, list: `["a","b"]`}),
				),
			},
		},
	})
}

func TestAccScheduleResource_InvalidSearchAttributes(t *testing.T) {
	cases := map[string]struct{ value, problem string }{
		"text that is not JSON":    {`"billing"`, `is\s+not\s+JSON`},
		"null":                     {`null`, `A\s+null\s+value`},
		"JSON null":                {`jsonencode(null)`, `has\s+to\s+be\s+a\s+string`},
		"object":                   {`jsonencode({ a = 1 })`, `has\s+to\s+be\s+a\s+string`},
		"empty list":               {`jsonencode([])`, `An\s+empty\s+list`},
		"list with a null":         {`jsonencode([null])`, `A\s+list\s+can\s+only\s+hold`},
		"list in a list":           {`jsonencode([["a"]])`, `A\s+list\s+can\s+only\s+hold`},
		"list with an object":      {`jsonencode([{}])`, `A\s+list\s+can\s+only\s+hold`},
		"list of two types":        {`jsonencode(["a", 1])`, `of\s+one\s+type`},
		"integer that is rounded":  {`9007199254740993`, `stores\s+it\s+as\s+9007199254740992`},
		"fraction that is rounded": {`"0.1000000000000000055"`, `stores\s+it\s+as\s+0\.1`},
		"number out of range":      {`"1e400"`, `out\s+of\s+the\s+range`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: providerConfig + fmt.Sprintf(`
resource "temporal_schedule" "test" {
  namespace   = "default"
  schedule_id = "provider-test-sa-invalid"

  search_attributes = {
    Team = %s
  }

  spec = {
    cron_items = ["15 8 * * *"]
  }

  state = {}

  policy_config = {}

  action = {
    workflow = {
      workflow_id   = "test-workflow-search-attributes"
      workflow_type = "TestWorkflow"
      task_queue    = "test-queue"
    }
  }
}
`, c.value),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(c.problem),
					},
				},
			})
		})
	}
}
