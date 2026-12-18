package temporal

import (
	"encoding/json"

	enumspb "go.temporal.io/api/enums/v1"
	workflowpb "go.temporal.io/api/workflow/v1"

	"github.com/gopcorn/kernel/sdk"
)

func infoOf(x *workflowpb.WorkflowExecutionInfo) sdk.WorkflowInfo {
	i := sdk.WorkflowInfo{ID: x.GetExecution().GetWorkflowId(), Name: x.GetType().GetName()}
	switch x.GetStatus() {
	case enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED:
		i.Status = sdk.WorkflowCompleted
	case enumspb.WORKFLOW_EXECUTION_STATUS_FAILED:
		i.Status = sdk.WorkflowFailed
	case enumspb.WORKFLOW_EXECUTION_STATUS_CANCELED:
		i.Status = sdk.WorkflowCanceled
	case enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED:
		i.Status = sdk.WorkflowTerminated
	case enumspb.WORKFLOW_EXECUTION_STATUS_TIMED_OUT:
		i.Status = sdk.WorkflowTimedOut
	default: // running, continued as new, or unknown
		i.Status = sdk.WorkflowRunning
	}
	if t := x.GetStartTime(); t != nil {
		i.Start = t.AsTime()
	}
	if t := x.GetCloseTime(); t != nil {
		i.End = t.AsTime()
	}
	return i
}

// errorBody reads the JSON error shape of sdk.Fail.
func errorBody(body []byte) (code, message string) {
	var b struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &b)
	return b.Error.Code, b.Error.Message
}
