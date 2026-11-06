package workflow

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	temporalworkflow "go.temporal.io/sdk/workflow"
)

const (
	ApprovalSignal = "approval"
	GetStateUpdate = "get_state"
	GetStateQuery  = "get_state_query"
)

func ChangeWorkflow(ctx temporalworkflow.Context, request ChangeRequest) (status ExecutionStatus, err error) {
	status.State = StateCreated
	if err := temporalworkflow.SetUpdateHandler(ctx, GetStateUpdate, func(context temporalworkflow.Context) (ExecutionStatus, error) {
		return status, nil
	}); err != nil {
		return status, err
	}
	if err := temporalworkflow.SetQueryHandler(ctx, GetStateQuery, func() (ExecutionStatus, error) {
		return status, nil
	}); err != nil {
		return status, err
	}
	defer func() {
		if ctx.Err() != nil {
			status.State = StateCancelled
			status.Reason = "workflow cancelled"
		}
	}()
	if request.ApprovalTimeout <= 0 {
		request.ApprovalTimeout = 5 * time.Minute
	}
	activityCtx := temporalworkflow.WithActivityOptions(ctx, temporalworkflow.ActivityOptions{
		StartToCloseTimeout: 5 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Millisecond, MaximumAttempts: 3},
	})

	status.State = StateRunning
	if err = temporalworkflow.ExecuteActivity(activityCtx, (*Activities).ValidateChange, request).Get(ctx, nil); err != nil {
		status.State = StateFailed
		status.Reason = "initial resource validation failed"
		return status, err
	}

	status.State = StateWaitingApproval
	approvalChannel := temporalworkflow.GetSignalChannel(ctx, ApprovalSignal)
	var decision ApprovalDecision
	timerCtx, cancelTimer := temporalworkflow.WithCancel(ctx)
	timer := temporalworkflow.NewTimer(timerCtx, request.ApprovalTimeout)
	selector := temporalworkflow.NewSelector(ctx)
	selector.AddReceive(approvalChannel, func(channel temporalworkflow.ReceiveChannel, more bool) {
		if !more {
			status.State = StateCancelled
			status.Reason = "approval channel closed"
			cancelTimer()
			return
		}
		channel.Receive(ctx, &decision)
		cancelTimer()
	})
	selector.AddFuture(timer, func(future temporalworkflow.Future) {
		status.State = StateApprovalExpired
		status.Reason = "approval expired"
	})
	selector.Select(ctx)
	if status.State == StateApprovalExpired {
		return status, nil
	}
	if status.State == StateCancelled {
		return status, ctx.Err()
	}
	if ctx.Err() != nil {
		return status, ctx.Err()
	}
	if !decision.Approved {
		status.State = StateRejected
		status.Reason = "approval rejected by " + decision.Approver
		return status, nil
	}

	status.State = StateExecuting
	input := struct {
		Request  ChangeRequest
		Decision ApprovalDecision
	}{Request: request, Decision: decision}
	if err = temporalworkflow.ExecuteActivity(activityCtx, (*Activities).AuthorizeApproval, input).Get(ctx, nil); err != nil {
		status.State = StateFailed
		status.Reason = "approval authorization or precondition failed"
		return status, err
	}
	if err = temporalworkflow.ExecuteActivity(activityCtx, (*Activities).ExecuteChange, request).Get(ctx, &status.Result); err != nil {
		status.State = StateFailed
		status.Reason = "simulated change failed"
		return status, err
	}

	status.State = StateVerifying
	if err = temporalworkflow.ExecuteActivity(activityCtx, (*Activities).VerifyChange, status.Result).Get(ctx, nil); err != nil {
		status.State = StateFailed
		status.Reason = "change verification failed"
		return status, err
	}
	status.State = StateSucceeded
	status.Reason = "simulated change verified"
	return status, nil
}

func ValidateRequest(request ChangeRequest) error {
	if request.RunID == "" || request.TenantID == "" || request.ResourceID == "" || request.RequestedBy == "" || request.IdempotencyKey == "" {
		return fmt.Errorf("run, tenant, resource, requester and idempotency key are required")
	}
	return nil
}
