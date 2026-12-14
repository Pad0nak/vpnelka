package license

import (
	"testing"
	"time"
)

func TestGenerateValidate(t *testing.T) {
	secret := "test-secret"
	until := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
	key := Generate(secret, until)

	expiry, err := Validate(key, secret, time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if !expiry.Equal(until) {
		t.Fatalf("expiry: %v != %v", expiry, until)
	}
}

func TestValidateWrongSecret(t *testing.T) {
	key := Generate("secret-A", time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC))
	if _, err := Validate(key, "secret-B", time.Now()); err == nil {
		t.Fatal("expected error for wrong secret")
	}
}

func TestValidateTampered(t *testing.T) {
	key := Generate("s", time.Now().Add(time.Hour))
	// подменяем срок на +100 лет, оставляя сигнатуру
	tampered := key[:3] + "6000000000" + key[len("v1.10-digits"):]
	if _, err := Validate(tampered, "s", time.Now()); err == nil {
		t.Fatal("expected error for tampered expiry")
	}
}

func TestValidateExpired(t *testing.T) {
	key := Generate("s", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	expiry, err := Validate(key, "s", now)
	if err == nil {
		t.Fatal("expected expired error")
	}
	if expiry.IsZero() {
		t.Fatal("expiry must be returned even when expired")
	}
}

func TestValidateGarbage(t *testing.T) {
	for _, bad := range []string{"", "hello", "v1.", "v1.abc.def"} {
		if _, err := Validate(bad, "s", time.Now()); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestCheck(t *testing.T) {
	secret := "s"
	now := time.Now()

	if st, _ := Check("", secret, now); st != StateTrial {
		t.Fatalf("empty: %s", st)
	}
	if st, _ := Check("garbage", secret, now); st != StateInvalid {
		t.Fatalf("garbage: %s", st)
	}
	if st, _ := Check(Generate(secret, now.Add(-time.Hour)), secret, now); st != StateExpired {
		t.Fatalf("expired: %s", st)
	}
	if st, _ := Check(Generate(secret, now.Add(time.Hour)), secret, now); st != StateActive {
		t.Fatalf("active: %s", st)
	}
}
