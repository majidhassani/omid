package postgres

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/session"
)

type SessionRepository struct{ db *pgxpool.Pool }

func NewSessionRepository(db *pgxpool.Pool) *SessionRepository { return &SessionRepository{db: db} }

func (r *SessionRepository) Create(ctx context.Context, token *session.RefreshToken) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO refresh_tokens (id, user_id, token_hash, expires_at, user_agent, client_ip, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		token.ID, token.UserID, token.TokenHash, token.ExpiresAt, token.UserAgent, token.ClientIP, token.CreatedAt)
	return mapErr(err, "refresh token not found")
}

func (r *SessionRepository) FindByHash(ctx context.Context, hash string) (*session.RefreshToken, error) {
	var token session.RefreshToken
	var revokedAt sql.NullTime
	var replacedBy sql.NullString
	err := r.db.QueryRow(ctx, `
		SELECT id, user_id, token_hash, expires_at, revoked_at, replaced_by::text, user_agent, client_ip, created_at
		FROM refresh_tokens WHERE token_hash=$1`, hash).
		Scan(&token.ID, &token.UserID, &token.TokenHash, &token.ExpiresAt, &revokedAt, &replacedBy,
			&token.UserAgent, &token.ClientIP, &token.CreatedAt)
	if err != nil {
		return nil, mapErr(err, "refresh token not found")
	}
	token.RevokedAt = nullTimePtr(revokedAt)
	token.ReplacedBy = nullUUIDPtr(replacedBy)
	return &token, nil
}

// Rotate revokes the presented token and stores its replacement together. The
// conditional update means a token replayed by an attacker finds nothing to
// revoke and the exchange fails.
func (r *SessionRepository) Rotate(ctx context.Context, currentID uuid.UUID, next *session.RefreshToken) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return mapErr(err, "refresh token not found")
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		INSERT INTO refresh_tokens (id, user_id, token_hash, expires_at, user_agent, client_ip, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		next.ID, next.UserID, next.TokenHash, next.ExpiresAt, next.UserAgent, next.ClientIP, next.CreatedAt); err != nil {
		return mapErr(err, "refresh token not found")
	}
	tag, err := tx.Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at=now(), replaced_by=$2
		WHERE id=$1 AND revoked_at IS NULL`, currentID, next.ID)
	if err := execOne(tag, err, "refresh token is no longer valid"); err != nil {
		return err
	}
	return mapErr(tx.Commit(ctx), "refresh token not found")
}

func (r *SessionRepository) Revoke(ctx context.Context, id uuid.UUID, at time.Time) error {
	_, err := r.db.Exec(ctx, "UPDATE refresh_tokens SET revoked_at=$2 WHERE id=$1 AND revoked_at IS NULL", id, at)
	return mapErr(err, "refresh token not found")
}

func (r *SessionRepository) RevokeAllForUser(ctx context.Context, userID uuid.UUID, at time.Time) (int, error) {
	tag, err := r.db.Exec(ctx, "UPDATE refresh_tokens SET revoked_at=$2 WHERE user_id=$1 AND revoked_at IS NULL", userID, at)
	if err != nil {
		return 0, mapErr(err, "refresh token not found")
	}
	return int(tag.RowsAffected()), nil
}
