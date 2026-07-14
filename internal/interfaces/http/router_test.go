package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/majid/omid-booking/internal/application"
	"github.com/majid/omid-booking/internal/shared/config"
	"go.uber.org/zap"
)

func TestCORSAllowsFrontendPreflight(t *testing.T) {
	router := NewRouter(application.Services{}, nil, config.Config{
		CORSAllowAll: true,
		UploadDir:    t.TempDir(),
	}, zap.NewNop())
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/otp/request", nil)
	req.Header.Set("Origin", "https://hora.ir")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "content-type,authorization")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusNoContent {
		t.Fatalf("got status %d, want 204", response.Code)
	}
	if origin := response.Header().Get("Access-Control-Allow-Origin"); origin != "*" {
		t.Fatalf("got allow origin %q, want *", origin)
	}
}
