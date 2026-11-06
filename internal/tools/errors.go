package tools

import "fmt"

type ErrorCode string

const (
	CodeUnauthenticated  ErrorCode = "unauthenticated"
	CodePermissionDenied ErrorCode = "permission_denied"
	CodeUnknownTool      ErrorCode = "unknown_tool"
	CodeInvalidArguments ErrorCode = "invalid_arguments"
	CodeTimeout          ErrorCode = "timeout"
	CodeExecution        ErrorCode = "execution"
	CodeOutputTooLarge   ErrorCode = "output_too_large"
)

type Error struct {
	Code ErrorCode
	Tool string
	Err  error
}

func (e *Error) Error() string {
	return fmt.Sprintf("tool %s: %s: %v", e.Tool, e.Code, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }
