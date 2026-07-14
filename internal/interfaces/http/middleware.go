package httpapi

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/auth"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"go.uber.org/zap"
)

type rateBucket struct {
	count   int
	resetAt time.Time
}

func rateLimitMiddleware(limit int, window time.Duration) gin.HandlerFunc {
	var mu sync.Mutex
	buckets := map[string]rateBucket{}
	return func(c *gin.Context) {
		now := time.Now()
		key := c.FullPath() + ":" + c.ClientIP()
		mu.Lock()
		if len(buckets) > 10000 {
			for existingKey, existing := range buckets {
				if now.After(existing.resetAt) {
					delete(buckets, existingKey)
				}
			}
		}
		bucket := buckets[key]
		if bucket.resetAt.IsZero() || now.After(bucket.resetAt) {
			bucket = rateBucket{resetAt: now.Add(window)}
		}
		if bucket.count >= limit {
			retry := int(time.Until(bucket.resetAt).Seconds()) + 1
			mu.Unlock()
			c.Header("Retry-After", strconv.Itoa(retry))
			fail(c, apperror.New(apperror.RateLimited, "request limit reached; try again later"))
			c.Abort()
			return
		}
		bucket.count++
		buckets[key] = bucket
		mu.Unlock()
		c.Next()
	}
}

const (
	contextUserID = "user_id"
	contextRole   = "role"
	contextClaims = "claims"
	requestIDKey  = "request_id"
)

func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader("X-Request-ID")
		if strings.TrimSpace(id) == "" {
			id = uuid.NewString()
		}
		c.Set(requestIDKey, id)
		c.Header("X-Request-ID", id)
		c.Next()
	}
}

func loggerMiddleware(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		fields := []zap.Field{
			zap.String("request_id", requestID(c)),
			zap.String("method", c.Request.Method),
			zap.String("path", c.FullPath()),
			zap.Int("status", c.Writer.Status()),
			zap.Duration("latency", time.Since(start)),
			zap.String("client_ip", c.ClientIP()),
		}
		if len(c.Errors) > 0 {
			log.Error("http request", append(fields, zap.Strings("errors", c.Errors.Errors()))...)
			return
		}
		log.Info("http request", fields...)
	}
}

func authMiddleware(issuer auth.TokenIssuer) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			fail(c, apperror.New(apperror.Unauthenticated, "missing bearer token"))
			c.Abort()
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
		claims, err := issuer.Parse(c.Request.Context(), token)
		if err != nil {
			fail(c, err)
			c.Abort()
			return
		}
		c.Set(contextUserID, claims.UserID)
		c.Set(contextRole, claims.Role)
		c.Set(contextClaims, claims)
		c.Next()
	}
}

func requireRoles(roles ...user.Role) gin.HandlerFunc {
	allowed := map[user.Role]struct{}{}
	for _, role := range roles {
		allowed[role] = struct{}{}
	}
	return func(c *gin.Context) {
		role, ok := currentRole(c)
		if !ok {
			fail(c, apperror.New(apperror.Unauthenticated, "authentication required"))
			c.Abort()
			return
		}
		if _, ok := allowed[role]; !ok {
			fail(c, apperror.New(apperror.Forbidden, "insufficient role"))
			c.Abort()
			return
		}
		c.Next()
	}
}

func currentUserID(c *gin.Context) (uuid.UUID, bool) {
	value, ok := c.Get(contextUserID)
	if !ok {
		return uuid.Nil, false
	}
	id, ok := value.(uuid.UUID)
	return id, ok
}

func currentRole(c *gin.Context) (user.Role, bool) {
	value, ok := c.Get(contextRole)
	if !ok {
		return "", false
	}
	role, ok := value.(user.Role)
	return role, ok
}

func requestID(c *gin.Context) string {
	value, ok := c.Get(requestIDKey)
	if !ok {
		return ""
	}
	id, _ := value.(string)
	return id
}
