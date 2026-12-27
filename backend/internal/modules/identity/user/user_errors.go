// Package user owns local identities linked to IAM.
package user

import "errors"

var (
	// ErrInvalidUser indicates that an identity violates its invariants.
	ErrInvalidUser = errors.New("invalid user")
	// ErrNotFound indicates that no local association matched the query.
	ErrNotFound = errors.New("user not found")
)
