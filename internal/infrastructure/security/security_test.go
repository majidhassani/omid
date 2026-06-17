package security

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/user"
)

func TestBcryptHasher(t *testing.T) {
	hasher := NewBcryptHasher(4)
	hash, err := hasher.Hash("Password123!")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if err := hasher.Compare(hash, "Password123!"); err != nil {
		t.Fatalf("compare password: %v", err)
	}
	if err := hasher.Compare(hash, "wrong"); err == nil {
		t.Fatal("expected wrong password to fail")
	}
}

func TestSeedPasswordHashMatchesDocumentation(t *testing.T) {
	hash := "$2a$10$9PI1xJhtvpuh5.wdQgjSK.szrY4ur3Z6r3ZfnCqGn0jAabG7a1VWu"
	if err := NewBcryptHasher(4).Compare(hash, "password"); err != nil {
		t.Fatalf("seed hash must match documented password: %v", err)
	}
}

func TestJWTManager(t *testing.T) {
	manager := NewJWTManager("test-secret", "test-issuer", time.Hour)
	u := user.User{ID: uuid.New(), Username: "customer", Role: user.RoleCustomer}
	token, claims, err := manager.Issue(context.Background(), u)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	parsed, err := manager.Parse(context.Background(), token)
	if err != nil {
		t.Fatalf("parse token: %v", err)
	}
	if parsed.UserID != claims.UserID || parsed.Role != user.RoleCustomer {
		t.Fatalf("unexpected claims: %+v", parsed)
	}
}
