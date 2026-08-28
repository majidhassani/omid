package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/majid/omid-booking/internal/application"
	"github.com/majid/omid-booking/internal/shared/config"
	"go.uber.org/zap"
)

func testRouter(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("/", NewRouter(application.Services{}, nil, nil, config.Config{
		CORSAllowAll: true,
		UploadDir:    t.TempDir(),
	}, zap.NewNop()))
	return mux
}

func TestCORSAllowsFrontendPreflight(t *testing.T) {
	router := testRouter(t)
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

// TestCORSAllowsAvailabilityAndIdempotency guards the headers and methods the
// new endpoints need: availability uses PUT, and manual bookings send an
// Idempotency-Key.
func TestCORSAllowsAvailabilityAndIdempotency(t *testing.T) {
	router := testRouter(t)
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/businesses/00000000-0000-0000-0000-000000000001/availability", nil)
	req.Header.Set("Origin", "https://hora.ir")
	req.Header.Set("Access-Control-Request-Method", http.MethodPut)
	req.Header.Set("Access-Control-Request-Headers", "content-type,authorization,idempotency-key")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusNoContent {
		t.Fatalf("got status %d, want 204", response.Code)
	}
	allowed := response.Header().Get("Access-Control-Allow-Methods")
	if !strings.Contains(allowed, http.MethodPut) {
		t.Fatalf("PUT must be allowed for availability, got %q", allowed)
	}
}

// TestProtectedRoutesRequireAuthentication checks the new owner endpoints are
// behind the auth middleware, so the server never trusts a caller-supplied id.
func TestProtectedRoutesRequireAuthentication(t *testing.T) {
	router := testRouter(t)
	businessID := "00000000-0000-0000-0000-000000000001"
	staffID := "00000000-0000-0000-0000-000000000002"
	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/businesses/" + businessID + "/availability"},
		{http.MethodPut, "/api/v1/businesses/" + businessID + "/availability"},
		{http.MethodPut, "/api/v1/businesses/" + businessID + "/availability/dates/2026-08-08"},
		{http.MethodDelete, "/api/v1/businesses/" + businessID + "/availability/dates/2026-08-08"},
		{http.MethodPost, "/api/v1/businesses/" + businessID + "/bookings/manual"},
		{http.MethodPost, "/api/v1/businesses/" + businessID + "/publish"},
		{http.MethodPost, "/api/v1/businesses/" + businessID + "/unpublish"},
		{http.MethodGet, "/api/v1/businesses/slug-availability?slug=hora-beauty"},
		{http.MethodPost, "/api/v1/auth/logout"},
		// Commercial access, staff lifecycle, dashboards, and preview links are
		// all owner-only, so none of them may answer an anonymous request.
		{http.MethodGet, "/api/v1/businesses/" + businessID + "/subscription"},
		{http.MethodGet, "/api/v1/businesses/" + businessID + "/stats"},
		{http.MethodPost, "/api/v1/businesses/" + businessID + "/preview-token"},
		{http.MethodPatch, "/api/v1/businesses/" + businessID + "/staff/" + staffID},
		{http.MethodDelete, "/api/v1/businesses/" + businessID + "/staff/" + staffID},
		{http.MethodPost, "/api/v1/payments/checkout"},
		{http.MethodGet, "/api/v1/payments/" + businessID},
		{http.MethodPost, "/api/v1/promo-codes/redeem"},
		{http.MethodPost, "/api/v1/admin/businesses/" + businessID + "/subscriptions/grant"},
		{http.MethodGet, "/api/v1/admin/audit-events"},
		{http.MethodGet, "/api/v1/admin/sms-messages"},
		{http.MethodGet, "/api/v1/admin/stats"},
	}
	for _, testCase := range cases {
		req := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s: got status %d, want 401", testCase.method, testCase.path, response.Code)
		}
	}
}

// TestPublicRoutesAreReachableWithoutAToken keeps the customer-facing routes
// open; they fail later for missing data, not for missing credentials.
//
// The two webhook endpoints belong here too: the SMS and payment providers call
// them directly and have no bearer token, so each authenticates its own request
// instead.
func TestPublicRoutesAreReachableWithoutAToken(t *testing.T) {
	router := testRouter(t)
	paths := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/public/bookings"},
		{http.MethodGet, "/api/v1/plans"},
		{http.MethodPost, "/api/v1/sms/webhook"},
		{http.MethodPost, "/api/v1/payments/webhook"},
	}
	for _, testCase := range paths {
		req := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code == http.StatusUnauthorized {
			t.Fatalf("%s %s must not require a bearer token", testCase.method, testCase.path)
		}
	}
}
