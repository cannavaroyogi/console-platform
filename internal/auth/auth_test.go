package auth

import (
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

func TestPassword(t *testing.T) {
	h, err := HashPassword("Correct-Horse-9")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(h, "Correct-Horse-9") || VerifyPassword(h, "wrong") {
		t.Fatal("verify mismatch")
	}
}

func TestPolicy(t *testing.T) {
	if ValidatePasswordPolicy("short") == nil || ValidatePasswordPolicy("alllowercase123") == nil {
		t.Fatal("weak password accepted")
	}
	if ValidatePasswordPolicy("Str0ngEnoughPw") != nil {
		t.Fatal("strong password rejected")
	}
}

func TestTOTPMatchesReference(t *testing.T) {
	key, _ := totp.Generate(totp.GenerateOpts{Issuer: "x", AccountName: "a@b"})
	now := time.Now()
	code, _ := totp.GenerateCode(key.Secret(), now)
	step := MatchTOTP(key.Secret(), code, now)
	if step != now.Unix()/30 {
		t.Fatalf("step %d", step)
	}
	prev, _ := totp.GenerateCode(key.Secret(), now.Add(-30*time.Second))
	if MatchTOTP(key.Secret(), prev, now) != now.Unix()/30-1 {
		t.Fatal("previous step not tolerated")
	}
	old, _ := totp.GenerateCode(key.Secret(), now.Add(-120*time.Second))
	if old != code && MatchTOTP(key.Secret(), old, now) != 0 {
		t.Fatal("old code accepted")
	}
}

func TestBackupCodes(t *testing.T) {
	c := NewBackupCodes(10)
	if len(c) != 10 || len(c[0]) != 9 {
		t.Fatal(c)
	}
	if NormalizeBackupCode(" ABCD EFGH ") != "abcd-efgh" {
		t.Fatal(NormalizeBackupCode(" ABCD EFGH "))
	}
}
