package identity

import "errors"

var (
	ErrUnauthenticated  = errors.New("identity: unauthenticated")
	ErrPermissionDenied = errors.New("identity: permission denied")
)
