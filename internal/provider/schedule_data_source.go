package provider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	commonv1 "go.temporal.io/api/common/v1"
	schedulev1 "go.temporal.io/api/schedule/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/grpc"
)

var (
	_ datasource.DataSource              = &ScheduleDataSource{}
	_ datasource.DataSourceWithConfigure = &ScheduleDataSource{}
)

func NewScheduleDataSource() datasource.DataSource {
	return &ScheduleDataSource{}
}

type ScheduleDataSource struct {
	client workflowservice.WorkflowServiceClient
}

func (d *ScheduleDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_schedule"
}

func (d *ScheduleDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Temporal Schedule data source",
		Attributes: map[string]schema.Attribute{
			"namespace": schema.StringAttribute{
				MarkdownDescription: "Namespace where the schedule resides",
				Required:            true,
			},
			"schedule_id": schema.StringAttribute{
				MarkdownDescription: "Unique identifier for the schedule",
				Required:            true,
			},
			"memo": schema.MapAttribute{
				MarkdownDescription: "Non-indexed key-value pairs for metadata. A JSON string is returned as its content, any other JSON value, including `null`, as its JSON text. " +
					"The type of the value is therefore not kept: the string `\"42\"` and the number `42` both read as `42`. Binary values are base64-encoded",
				ElementType: types.StringType,
				Computed:    true,
			},
			"search_attributes": schema.MapAttribute{
				MarkdownDescription: "Indexed attributes of the schedule. Each value is the JSON encoding of the attribute value, for example `\"billing\"`, `42` or `[\"a\",\"b\"]`",
				ElementType:         types.StringType,
				Computed:            true,
			},
			"spec": schema.SingleNestedAttribute{
				MarkdownDescription: "Schedule specification",
				Computed:            true,
				Attributes: map[string]schema.Attribute{
					"intervals": schema.ListNestedAttribute{
						MarkdownDescription: "Time intervals for schedule. Empty when the schedule has none",
						Computed:            true,
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"every": schema.StringAttribute{
									MarkdownDescription: "Duration of the interval (e.g., '24h')",
									Computed:            true,
								},
								"offset": schema.StringAttribute{
									MarkdownDescription: "Offset from the interval (e.g., '1h')",
									Computed:            true,
								},
							},
						},
					},
					"calendar_items": schema.ListNestedAttribute{
						MarkdownDescription: "Calendar expressions for schedule. Temporal compiles cron expressions into calendar expressions, so they are returned here as well. Empty when the schedule has none",
						Computed:            true,
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"year": schema.StringAttribute{
									MarkdownDescription: "Year specification (e.g., '2022', '2022-2025'). Empty when every year matches",
									Computed:            true,
								},
								"month": schema.StringAttribute{
									MarkdownDescription: "Month specification in numeric format (e.g., '1', '1,2,9', '1-12')",
									Computed:            true,
								},
								"day_of_month": schema.StringAttribute{
									MarkdownDescription: "Day of month specification (e.g., '1', '1,15', '1-31')",
									Computed:            true,
								},
								"day_of_week": schema.StringAttribute{
									MarkdownDescription: "Day of week specification in numeric format (e.g., '1', '1-6', '1,3,5')",
									Computed:            true,
								},
								"hour": schema.StringAttribute{
									MarkdownDescription: "Hour specification (e.g., '9', '9-17', '11-14')",
									Computed:            true,
								},
								"minute": schema.StringAttribute{
									MarkdownDescription: "Minute specification (e.g., '0', '0,30')",
									Computed:            true,
								},
								"second": schema.StringAttribute{
									MarkdownDescription: "Second specification (e.g., '0', '0,30')",
									Computed:            true,
								},
								"comment": schema.StringAttribute{
									MarkdownDescription: "Comment describing this calendar entry",
									Computed:            true,
								},
							},
						},
					},
					"cron_items": schema.ListAttribute{
						MarkdownDescription: "Traditional cron expressions. Temporal compiles them into `calendar_items`, so this is normally empty",
						ElementType:         types.StringType,
						Computed:            true,
					},
					"start_time": schema.StringAttribute{
						MarkdownDescription: "Start time of the schedule (RFC3339)",
						Computed:            true,
					},
					"end_time": schema.StringAttribute{
						MarkdownDescription: "End time of the schedule (RFC3339)",
						Computed:            true,
					},
					"jitter": schema.StringAttribute{
						MarkdownDescription: "Jitter duration to add randomness to scheduled times",
						Computed:            true,
					},
					"time_zone": schema.StringAttribute{
						MarkdownDescription: "Time zone for the schedule. Empty when the schedule uses the server default (UTC)",
						Computed:            true,
					},
				},
			},
			"action": schema.SingleNestedAttribute{
				MarkdownDescription: "Action to execute on schedule",
				Computed:            true,
				Attributes: map[string]schema.Attribute{
					"workflow": schema.SingleNestedAttribute{
						MarkdownDescription: "Workflow action",
						Computed:            true,
						Attributes: map[string]schema.Attribute{
							"workflow_id": schema.StringAttribute{
								MarkdownDescription: "Workflow ID",
								Computed:            true,
							},
							"workflow_type": schema.StringAttribute{
								MarkdownDescription: "Workflow Type",
								Computed:            true,
							},
							"task_queue": schema.StringAttribute{
								MarkdownDescription: "Task Queue",
								Computed:            true,
							},
							"input": schema.StringAttribute{
								MarkdownDescription: "Workflow input (JSON): the first argument when the workflow is started with several, all of which are in `inputs`. Input that is not text is base64-encoded, which is reported with a warning",
								Computed:            true,
							},
							"inputs": schema.ListAttribute{
								MarkdownDescription: "All workflow arguments, in order, each one as JSON. An argument that is not text is base64-encoded, which is reported with a warning. Empty when the workflow is started without arguments",
								ElementType:         types.StringType,
								Computed:            true,
							},
							"execution_timeout": schema.StringAttribute{
								MarkdownDescription: "Execution timeout",
								Computed:            true,
							},
							"run_timeout": schema.StringAttribute{
								MarkdownDescription: "Run timeout",
								Computed:            true,
							},
							"task_timeout": schema.StringAttribute{
								MarkdownDescription: "Task timeout",
								Computed:            true,
							},
							"retry_policy": schema.SingleNestedAttribute{
								MarkdownDescription: "How a failed workflow is retried. Null when the workflow is not retried. An argument that is null is left to the server default",
								Computed:            true,
								Attributes: map[string]schema.Attribute{
									"initial_interval": schema.StringAttribute{
										MarkdownDescription: "Wait before the first retry",
										Computed:            true,
									},
									"backoff_coefficient": schema.Float64Attribute{
										MarkdownDescription: "Factor by which the wait grows after each retry",
										Computed:            true,
									},
									"maximum_interval": schema.StringAttribute{
										MarkdownDescription: "Longest wait between retries",
										Computed:            true,
									},
									"maximum_attempts": schema.Int64Attribute{
										MarkdownDescription: "Number of attempts, the first one included. Null when the number is not limited",
										Computed:            true,
									},
									"non_retryable_error_types": schema.ListAttribute{
										MarkdownDescription: "Types of application errors after which the workflow is not retried",
										ElementType:         types.StringType,
										Computed:            true,
									},
								},
							},
							"memo": schema.MapAttribute{
								MarkdownDescription: "Non-indexed key-value pairs for the workflows that the schedule starts. Each value is the JSON encoding of the memo value. A value that is not text is base64-encoded, which is reported with a warning",
								ElementType:         types.StringType,
								Computed:            true,
							},
							"search_attributes": schema.MapAttribute{
								MarkdownDescription: "Indexed attributes for the workflows that the schedule starts. Each value is the JSON encoding of the attribute value",
								ElementType:         types.StringType,
								Computed:            true,
							},
							"static_summary": schema.StringAttribute{
								MarkdownDescription: "Short description of the workflows that the schedule starts",
								Computed:            true,
							},
							"static_details": schema.StringAttribute{
								MarkdownDescription: "Longer description of the workflows that the schedule starts",
								Computed:            true,
							},
						},
					},
				},
			},
			"state": schema.SingleNestedAttribute{
				MarkdownDescription: "Schedule state",
				Computed:            true,
				Attributes: map[string]schema.Attribute{
					"paused": schema.BoolAttribute{
						MarkdownDescription: "Whether the schedule is paused",
						Computed:            true,
					},
					"limited_actions": schema.BoolAttribute{
						MarkdownDescription: "Whether the schedule is limited to a specific number of actions",
						Computed:            true,
					},
					"remaining_actions": schema.Int64Attribute{
						MarkdownDescription: "Remaining allowed actions",
						Computed:            true,
					},
					"notes": schema.StringAttribute{
						MarkdownDescription: "Notes",
						Computed:            true,
					},
				},
			},
			"policy_config": schema.SingleNestedAttribute{
				MarkdownDescription: "Schedule policy configuration",
				Computed:            true,
				Attributes: map[string]schema.Attribute{
					"overlap_policy": schema.StringAttribute{
						MarkdownDescription: "Policy for handling overlapping Workflow Executions",
						Computed:            true,
					},
					"catchup_window": schema.StringAttribute{
						MarkdownDescription: "Maximum catch-up time for when the Service is unavailable",
						Computed:            true,
					},
					"pause_on_failure": schema.BoolAttribute{
						MarkdownDescription: "Pause the schedule on action failure",
						Computed:            true,
					},
				},
			},
		},
	}
}

func (d *ScheduleDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	connection, ok := req.ProviderData.(grpc.ClientConnInterface)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected grpc.ClientConnInterface, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	d.client = workflowservice.NewWorkflowServiceClient(connection)
}

func (d *ScheduleDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data ScheduleResourceModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	describeResp, err := d.client.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{
		Namespace:  data.Namespace.ValueString(),
		ScheduleId: data.ScheduleID.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Reading Schedule",
			fmt.Sprintf("Could not read schedule %s in namespace %s: %s", data.ScheduleID.ValueString(), data.Namespace.ValueString(), err.Error()),
		)
		return
	}

	memo, diags := scheduleMemoToMap(ctx, describeResp.GetMemo())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	searchAttributes, diags := scheduleSearchAttributesToMap(ctx, describeResp.GetSearchAttributes())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	schedule := describeResp.GetSchedule()
	action, diags := convertScheduleAction(schedule.GetAction(), true)
	resp.Diagnostics.Append(diags...)

	data.Memo = memo
	data.SearchAttributes = searchAttributes
	data.Spec = scheduleDataSourceSpec(schedule.GetSpec())
	data.Action = action
	data.State = &ScheduleStateModel{
		Paused:           types.BoolValue(schedule.GetState().GetPaused()),
		LimitedActions:   types.BoolValue(schedule.GetState().GetLimitedActions()),
		RemainingActions: types.Int64Value(schedule.GetState().GetRemainingActions()),
		Notes:            types.StringValue(schedule.GetState().GetNotes()),
	}
	data.Policy = &SchedulePolicyModel{
		Overlap:        types.StringValue(schedule.GetPolicies().GetOverlapPolicy().String()),
		CatchupWindow:  types.StringValue(formatDurationCanonical(schedule.GetPolicies().GetCatchupWindow())),
		PauseOnFailure: types.BoolValue(schedule.GetPolicies().GetPauseOnFailure()),
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func scheduleDataSourceSpec(spec *schedulev1.ScheduleSpec) *ScheduleSpecModel {
	model := convertScheduleSpec(spec)
	if model == nil {
		return nil
	}

	if model.Intervals == nil {
		model.Intervals = []IntervalModel{}
	}
	if model.CalendarItems == nil {
		model.CalendarItems = []CalendarModel{}
	}
	if model.CronItems == nil {
		model.CronItems = []types.String{}
	}

	return model
}

func scheduleMemoToMap(ctx context.Context, memo *commonv1.Memo) (types.Map, diag.Diagnostics) {
	var diags diag.Diagnostics

	values := make(map[string]string, len(memo.GetFields()))
	for key, payload := range memo.GetFields() {
		var decoded *string
		if err := json.Unmarshal(payload.GetData(), &decoded); err == nil && decoded != nil {
			values[key] = *decoded
			continue
		}

		text, binary := payloadText(payload)
		if binary {
			diags.AddWarning(
				"Binary Schedule Memo Value",
				fmt.Sprintf("Memo value %q is not text (it may be encrypted by a payload codec) and is returned base64-encoded.", key),
			)
		}
		values[key] = text
	}

	result, mapDiags := types.MapValueFrom(ctx, types.StringType, values)
	diags.Append(mapDiags...)

	return result, diags
}
