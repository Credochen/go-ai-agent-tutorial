package store

import "errors"

var (
	ErrNotFound        = errors.New("store: not found")
	ErrConflict        = errors.New("store: conflict")
	ErrInvalid         = errors.New("store: invalid")
	ErrApprovalExpired = errors.New("store: approval expired")
)
