package workflow

import "context"

type Activities struct {
	Simulator *ChangeSimulator
}

func (a *Activities) ValidateChange(ctx context.Context, request ChangeRequest) error {
	return a.Simulator.ValidateChange(ctx, request)
}

func (a *Activities) AuthorizeApproval(ctx context.Context, input struct {
	Request  ChangeRequest
	Decision ApprovalDecision
}) error {
	return a.Simulator.AuthorizeApproval(ctx, input.Request, input.Decision)
}

func (a *Activities) ExecuteChange(ctx context.Context, request ChangeRequest) (ChangeResult, error) {
	return a.Simulator.ExecuteChange(ctx, request)
}

func (a *Activities) VerifyChange(ctx context.Context, result ChangeResult) error {
	return a.Simulator.VerifyChange(ctx, result)
}
