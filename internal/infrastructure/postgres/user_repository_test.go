package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/user"
)

func TestUserRepositoryCreateAndFindByUsername(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run postgres repository tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	defer pool.Close()

	repo := NewUserRepository(pool)
	u, err := user.New("repo-"+uuid.NewString(), "$2a$10$testhash", "Repo User", user.RoleCustomer, time.Now())
	if err != nil {
		t.Fatalf("new user: %v", err)
	}
	if err := repo.Create(ctx, u); err != nil {
		t.Fatalf("create user: %v", err)
	}
	found, err := repo.FindByUsername(ctx, u.Username)
	if err != nil {
		t.Fatalf("find user: %v", err)
	}
	if found.ID != u.ID {
		t.Fatalf("expected %s, got %s", u.ID, found.ID)
	}
}
