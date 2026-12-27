package user

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

// ID is the stable 32-character lowercase hexadecimal user identifier.
type ID string

// ParseID validates a persisted user identifier.
func ParseID(raw string) (ID, error) {
	if len(raw) != 32 {
		return "", ErrInvalidUser
	}
	for _, value := range raw {
		if (value < '0' || value > '9') && (value < 'a' || value > 'f') {
			return "", ErrInvalidUser
		}
	}
	return ID(raw), nil
}

// String returns the persisted identifier.
func (id ID) String() string { return string(id) }

// User links one Blog account to a verified IAM identity.
type User struct {
	// ID is the local identifier used by content and Agent.
	ID ID
	// IAMIssuer is the exact issuer verified by the authentication layer.
	IAMIssuer string
	// IAMUserID is the issuer-scoped subject, not the local ID.
	IAMUserID string
	// CreatedAt is the time of the first successful association.
	CreatedAt time.Time
	// UpdatedAt is nil until the local record changes.
	UpdatedAt *time.Time
}

func validateIdentity(issuer, subject string) error {
	if issuer == "" || issuer != strings.TrimSpace(issuer) || len(subject) != 36 {
		return ErrInvalidUser
	}
	if id, err := uuid.Parse(subject); err != nil || id == uuid.Nil {
		return ErrInvalidUser
	}
	return nil
}
