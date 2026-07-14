package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

type Envelope struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
	Errors  any    `json:"errors,omitempty"`
	Meta    any    `json:"meta,omitempty"`
}

func ok(c *gin.Context, message string, data any, meta any) {
	c.JSON(http.StatusOK, Envelope{Success: true, Message: message, Data: data, Meta: meta})
}

func created(c *gin.Context, message string, data any) {
	c.JSON(http.StatusCreated, Envelope{Success: true, Message: message, Data: data})
}

func noContent(c *gin.Context, message string) {
	c.JSON(http.StatusOK, Envelope{Success: true, Message: message})
}

func fail(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	kind := apperror.KindOf(err)
	switch kind {
	case apperror.Invalid:
		status = http.StatusBadRequest
	case apperror.Unauthenticated, apperror.Unauthorized:
		status = http.StatusUnauthorized
	case apperror.Forbidden:
		status = http.StatusForbidden
	case apperror.NotFound:
		status = http.StatusNotFound
	case apperror.Conflict:
		status = http.StatusConflict
	case apperror.Unavailable:
		status = http.StatusServiceUnavailable
	case apperror.RateLimited:
		status = http.StatusTooManyRequests
	}
	message := apperror.MessageOf(err)
	if status == http.StatusInternalServerError {
		message = "unexpected error"
		_ = c.Error(err)
	}
	c.JSON(status, Envelope{
		Success: false,
		Message: message,
		Errors:  []map[string]string{{"code": string(kind), "message": message}},
	})
}
