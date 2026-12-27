package user

import "fmt"

func userFromRecord(row userRecord) (*User, error) {
	id, err := ParseID(row.ID)
	if err != nil {
		return nil, fmt.Errorf("map user id: %w", err)
	}
	if err := validateIdentity(row.IAMIssuer, row.IAMUserID); err != nil {
		return nil, fmt.Errorf("map user identity: %w", err)
	}
	if row.CreatedAt.IsZero() {
		return nil, fmt.Errorf("map user creation time: %w", ErrInvalidUser)
	}
	value := User{ID: id, IAMIssuer: row.IAMIssuer, IAMUserID: row.IAMUserID, CreatedAt: row.CreatedAt.UTC()}
	if row.UpdatedAt != nil {
		updated := row.UpdatedAt.UTC()
		value.UpdatedAt = &updated
	}
	return &value, nil
}
