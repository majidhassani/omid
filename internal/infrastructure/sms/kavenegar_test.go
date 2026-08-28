package sms

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	domainsms "github.com/majid/omid-booking/internal/domain/sms"
)

func TestKavenegarRefusesToStartWithoutAnAPIKey(t *testing.T) {
	if _, err := NewKavenegarProvider(KavenegarConfig{}); err == nil {
		t.Fatal("a provider with no API key must refuse to start rather than queue undeliverable messages")
	}
}

func TestKavenegarSendsFormEncodedAndReturnsTheMessageID(t *testing.T) {
	var gotPath, gotBody, gotContentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotPath, gotBody, gotContentType = r.URL.Path, string(body), r.Header.Get("Content-Type")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"return":{"status":200,"message":"ok"},"entries":[{"messageid":8792343,"status":1}]}`)
	}))
	defer server.Close()

	provider, err := NewKavenegarProvider(KavenegarConfig{APIKey: "secret-key", Sender: "10004346", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	result, err := provider.Send(context.Background(), "+989121234567", "کد ورود هورا: 12345")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if result.ProviderMessageID != "8792343" || result.Provider != "kavenegar" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if gotPath != "/v1/secret-key/sms/send.json" {
		t.Fatalf("unexpected path %s", gotPath)
	}
	if !strings.HasPrefix(gotContentType, "application/x-www-form-urlencoded") {
		t.Fatalf("the body must be form encoded so a code never lands in a URL, got %s", gotContentType)
	}
	// The stored +98 form has to reach the gateway as a domestic 09 number.
	values, err := url.ParseQuery(gotBody)
	if err != nil {
		t.Fatal(err)
	}
	if values.Get("receptor") != "09121234567" {
		t.Fatalf("expected a domestic number, got %s", values.Get("receptor"))
	}
	if values.Get("sender") != "10004346" {
		t.Fatalf("expected the configured sender line, got %s", values.Get("sender"))
	}
}

func TestKavenegarReportsAnEnvelopeFailureAsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Kavenegar reports its own failures inside an HTTP 200.
		_, _ = io.WriteString(w, `{"return":{"status":418,"message":"account is not active"},"entries":null}`)
	}))
	defer server.Close()

	provider, _ := NewKavenegarProvider(KavenegarConfig{APIKey: "k", BaseURL: server.URL})
	if _, err := provider.Send(context.Background(), "+989121234567", "hello"); err == nil {
		t.Fatal("expected the vendor envelope rather than the HTTP status to decide")
	}
}

func TestKavenegarDecodesDeliveryCallbacks(t *testing.T) {
	provider, _ := NewKavenegarProvider(KavenegarConfig{APIKey: "k"})
	form := url.Values{}
	form.Set("data", `[{"messageid":8792343,"status":10},{"messageid":8792344,"status":11},{"messageid":8792345,"status":1}]`)

	reports, err := provider.DecodeReceipts(nil, form)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(reports) != 3 {
		t.Fatalf("expected three reports, got %d", len(reports))
	}
	want := []domainsms.Outcome{domainsms.OutcomeDelivered, domainsms.OutcomeFailed, domainsms.OutcomeInFlight}
	for index, outcome := range want {
		if reports[index].Outcome != outcome {
			t.Fatalf("report %d: expected %s, got %s", index, outcome, reports[index].Outcome)
		}
	}
	if reports[0].ProviderMessageID != "8792343" || reports[0].ProviderStatus != "DELIVERED" {
		t.Fatalf("unexpected first report: %+v", reports[0])
	}
}

func TestKavenegarDecodesACallbackPostedAsABareBody(t *testing.T) {
	provider, _ := NewKavenegarProvider(KavenegarConfig{APIKey: "k"})
	reports, err := provider.DecodeReceipts([]byte(`{"messageid":42,"status":10}`), url.Values{})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(reports) != 1 || reports[0].ProviderMessageID != "42" || reports[0].Outcome != domainsms.OutcomeDelivered {
		t.Fatalf("unexpected reports: %+v", reports)
	}
}
