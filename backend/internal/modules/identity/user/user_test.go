package user

import (
	"errors"
	"testing"
	"time"
)

const (
	issuer  = "https://iam.test/"
	subject = "11111111-1111-4111-8111-111111111111"
)

// TestParseID_acceptsLowerHexOnly 验证本地 ID 的存储格式。
func TestParseID_acceptsLowerHexOnly(t *testing.T) {
	valid, err := ParseID("00000000000000000000000000000001")
	if err != nil || valid.String() != "00000000000000000000000000000001" {
		t.Fatalf("valid id = %q, err = %v", valid, err)
	}
	for _, value := range []string{"", "1", "0000000000000000000000000000000G", "00000000000000000000000000000001 "} {
		if _, err := ParseID(value); !errors.Is(err, ErrInvalidUser) {
			t.Fatalf("ParseID(%q) error = %v", value, err)
		}
	}
}

// TestUserFromRecord_requiresVerifiedIdentity 本地账户只保留有效的 IAM 关联，不再验证密码。
func TestUserFromRecord_requiresVerifiedIdentity(t *testing.T) {
	record := userRecord{
		ID: "00000000000000000000000000000001", IAMIssuer: issuer, IAMUserID: subject,
		CreatedAt: time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC),
	}
	value, err := userFromRecord(record)
	if err != nil || value.ID.String() != record.ID || value.IAMIssuer != issuer || value.IAMUserID != subject ||
		!value.CreatedAt.Equal(record.CreatedAt) || value.UpdatedAt != nil {
		t.Fatalf("user=%+v err=%v", value, err)
	}
	for _, tc := range []struct{ issuer, subject string }{
		{"", subject},
		{" " + issuer, subject},
		{issuer, "admin"},
		{issuer, "00000000-0000-0000-0000-000000000000"},
	} {
		record.IAMIssuer, record.IAMUserID = tc.issuer, tc.subject
		if got, err := userFromRecord(record); !errors.Is(err, ErrInvalidUser) || got != nil {
			t.Fatalf("invalid identity %+v: user=%+v err=%v", tc, got, err)
		}
	}
}

// TestNewRepository_rejectsNilDatabase 验证仓储必须绑定数据库。
func TestNewRepository_rejectsNilDatabase(t *testing.T) {
	if _, err := NewRepository(nil); err == nil {
		t.Fatal("nil database was accepted")
	}
}
