package security

import (
	"context"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/auth"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

type JWTManager struct {
	secret []byte
	issuer string
	ttl    time.Duration
}

type jwtClaims struct {
	UserID   string    `json:"user_id"`
	Username string    `json:"username"`
	Role     user.Role `json:"role"`
	jwt.RegisteredClaims
}

func NewJWTManager(secret, issuer string, ttl time.Duration) JWTManager {
	return JWTManager{secret: []byte(secret), issuer: issuer, ttl: ttl}
}

func (m JWTManager) Issue(ctx context.Context, u user.User) (string, auth.Claims, error) {
	_ = ctx
	now := time.Now().UTC()
	expires := now.Add(m.ttl)
	claims := jwtClaims{
		UserID:   u.ID.String(),
		Username: u.Username,
		Role:     u.Role,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    m.issuer,
			Subject:   u.ID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expires),
			ID:        uuid.NewString(),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(m.secret)
	if err != nil {
		return "", auth.Claims{}, err
	}
	return signed, auth.Claims{
		UserID:    u.ID,
		Username:  u.Username,
		Role:      u.Role,
		IssuedAt:  now,
		ExpiresAt: expires,
	}, nil
}

func (m JWTManager) Parse(ctx context.Context, raw string) (auth.Claims, error) {
	_ = ctx
	claims := jwtClaims{}
	token, err := jwt.ParseWithClaims(raw, &claims, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, apperror.New(apperror.Unauthenticated, "unexpected token signing method")
		}
		return m.secret, nil
	}, jwt.WithIssuer(m.issuer))
	if err != nil || !token.Valid {
		return auth.Claims{}, apperror.New(apperror.Unauthenticated, "invalid access token")
	}
	userID, err := uuid.Parse(claims.UserID)
	if err != nil {
		return auth.Claims{}, apperror.New(apperror.Unauthenticated, "invalid token subject")
	}
	issuedAt := time.Time{}
	if claims.IssuedAt != nil {
		issuedAt = claims.IssuedAt.Time
	}
	expiresAt := time.Time{}
	if claims.ExpiresAt != nil {
		expiresAt = claims.ExpiresAt.Time
	}
	return auth.Claims{
		UserID:    userID,
		Username:  claims.Username,
		Role:      claims.Role,
		IssuedAt:  issuedAt,
		ExpiresAt: expiresAt,
	}, nil
}
