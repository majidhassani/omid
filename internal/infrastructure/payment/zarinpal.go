// Package payment holds the payment gateway adapters. A vendor plugs in behind
// billing.Gateway, so adding one means adding an adapter and a config value
// with no change to any caller.
package payment

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/majid/omid-booking/internal/domain/billing"
)

// ZarinpalConfig carries the credentials of a Zarinpal merchant account.
// Zarinpal is a domestic Iranian gateway, so it settles in rials without an
// international acquirer.
type ZarinpalConfig struct {
	MerchantID string
	// CallbackURL is where Zarinpal returns the customer. The gateway appends
	// its Authority and Status to it.
	CallbackURL string
	// BaseURL is overridable so a sandbox or a test server can stand in.
	BaseURL string
	// StartPayURL is where the customer is sent to authorise the payment.
	StartPayURL string
	// WebhookSecret authenticates the server-to-server notification. Zarinpal
	// itself returns the customer over a redirect rather than signing a
	// callback, so this secret is what the notification endpoint trusts.
	WebhookSecret string
	Timeout       time.Duration
}

// ZarinpalGateway talks to Zarinpal's REST API.
type ZarinpalGateway struct {
	config ZarinpalConfig
	client *http.Client
}

// NewZarinpalGateway refuses to start without a merchant id, so a deployment
// cannot quietly accept checkouts it could never settle.
func NewZarinpalGateway(config ZarinpalConfig) (*ZarinpalGateway, error) {
	if strings.TrimSpace(config.MerchantID) == "" {
		return nil, fmt.Errorf("zarinpal: PAYMENT_ZARINPAL_MERCHANT_ID is required")
	}
	if strings.TrimSpace(config.BaseURL) == "" {
		config.BaseURL = "https://payment.zarinpal.com"
	}
	if strings.TrimSpace(config.StartPayURL) == "" {
		config.StartPayURL = strings.TrimRight(config.BaseURL, "/") + "/pg/StartPay"
	}
	if config.Timeout <= 0 {
		config.Timeout = 20 * time.Second
	}
	config.BaseURL = strings.TrimRight(config.BaseURL, "/")
	config.StartPayURL = strings.TrimRight(config.StartPayURL, "/")
	return &ZarinpalGateway{config: config, client: &http.Client{Timeout: config.Timeout}}, nil
}

func (g *ZarinpalGateway) Name() string { return "zarinpal" }

type zarinpalRequestPayload struct {
	MerchantID  string `json:"merchant_id"`
	Amount      int64  `json:"amount"`
	Description string `json:"description"`
	CallbackURL string `json:"callback_url"`
}

type zarinpalResponse struct {
	Data struct {
		Code      int    `json:"code"`
		Message   string `json:"message"`
		Authority string `json:"authority"`
		RefID     int64  `json:"ref_id"`
	} `json:"data"`
	Errors json.RawMessage `json:"errors"`
}

// StartCheckout registers the payment and returns where to send the customer.
// The amount comes from the stored payment, which was itself copied from the
// server-owned plan.
func (g *ZarinpalGateway) StartCheckout(ctx context.Context, payment billing.Payment, callbackURL string) (billing.CheckoutSession, error) {
	if strings.TrimSpace(callbackURL) == "" {
		callbackURL = g.config.CallbackURL
	}
	body, err := json.Marshal(zarinpalRequestPayload{
		MerchantID:  g.config.MerchantID,
		Amount:      payment.AmountRial,
		Description: "اشتراک هورا - " + payment.PlanCode,
		CallbackURL: callbackURL,
	})
	if err != nil {
		return billing.CheckoutSession{}, fmt.Errorf("zarinpal: build request: %w", err)
	}

	endpoint := g.config.BaseURL + "/pg/v4/payment/request.json"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return billing.CheckoutSession{}, fmt.Errorf("zarinpal: build request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")

	parsed, err := g.call(request)
	if err != nil {
		return billing.CheckoutSession{}, err
	}
	// Zarinpal reports 100 for a fresh request and 101 for one it has already
	// seen; both hand back a usable authority.
	if parsed.Data.Code != 100 && parsed.Data.Code != 101 {
		return billing.CheckoutSession{}, fmt.Errorf("zarinpal: refused the request with code %d: %s",
			parsed.Data.Code, parsed.Data.Message)
	}
	if strings.TrimSpace(parsed.Data.Authority) == "" {
		return billing.CheckoutSession{}, fmt.Errorf("zarinpal: accepted the request but returned no authority")
	}
	return billing.CheckoutSession{
		Reference:   parsed.Data.Authority,
		RedirectURL: g.config.StartPayURL + "/" + url.PathEscape(parsed.Data.Authority),
	}, nil
}

// VerifyCallback authenticates a notification and then asks Zarinpal itself
// what happened.
//
// The notification only tells this server which authority to look at; it never
// decides the outcome. The verify call to Zarinpal is what settles the payment
// and reports the amount, so a forged or replayed notification cannot mark
// anything paid.
func (g *ZarinpalGateway) VerifyCallback(ctx context.Context, body []byte, form url.Values, headers map[string]string) (billing.GatewayCallback, error) {
	if strings.TrimSpace(g.config.WebhookSecret) == "" {
		return billing.GatewayCallback{}, fmt.Errorf("zarinpal: PAYMENT_WEBHOOK_SECRET is not configured")
	}
	if !verifySharedSecret(g.config.WebhookSecret, body, headers) {
		return billing.GatewayCallback{}, fmt.Errorf("zarinpal: the notification could not be verified")
	}

	authority, status, amount := readCallbackFields(body, form)
	if authority == "" {
		return billing.GatewayCallback{}, fmt.Errorf("zarinpal: the notification named no authority")
	}
	// A customer who abandoned the page comes back with NOK, and there is
	// nothing to verify.
	if strings.EqualFold(status, "NOK") {
		return billing.GatewayCallback{Reference: authority, Succeeded: false, Reason: "cancelled at the gateway"}, nil
	}
	if amount <= 0 {
		return billing.GatewayCallback{}, fmt.Errorf("zarinpal: the notification carried no amount to verify")
	}

	payload, err := json.Marshal(map[string]any{
		"merchant_id": g.config.MerchantID,
		"amount":      amount,
		"authority":   authority,
	})
	if err != nil {
		return billing.GatewayCallback{}, fmt.Errorf("zarinpal: build verify request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		g.config.BaseURL+"/pg/v4/payment/verify.json", bytes.NewReader(payload))
	if err != nil {
		return billing.GatewayCallback{}, fmt.Errorf("zarinpal: build verify request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")

	parsed, err := g.call(request)
	if err != nil {
		return billing.GatewayCallback{}, err
	}
	verified := amount
	switch parsed.Data.Code {
	case 100, 101:
		// 100 is a fresh settlement, 101 is one Zarinpal already settled. Both
		// mean the money moved, and the caller's own once-only update is what
		// stops the second one granting a second subscription.
		return billing.GatewayCallback{
			Reference: authority,
			PaymentID: strconv.FormatInt(parsed.Data.RefID, 10),
			Succeeded: true,
			Amount:    &verified,
		}, nil
	default:
		return billing.GatewayCallback{
			Reference: authority,
			Succeeded: false,
			Reason:    fmt.Sprintf("zarinpal verification failed with code %d: %s", parsed.Data.Code, parsed.Data.Message),
		}, nil
	}
}

func (g *ZarinpalGateway) call(request *http.Request) (*zarinpalResponse, error) {
	response, err := g.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("zarinpal: %w", err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("zarinpal: read response: %w", err)
	}
	var parsed zarinpalResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("zarinpal: unexpected response (HTTP %d)", response.StatusCode)
	}
	return &parsed, nil
}

// readCallbackFields reads the authority, status, and amount out of either a
// JSON body or form data, so the endpoint works whichever shape arrives.
func readCallbackFields(body []byte, form url.Values) (authority, status string, amount int64) {
	authority = strings.TrimSpace(form.Get("Authority"))
	if authority == "" {
		authority = strings.TrimSpace(form.Get("authority"))
	}
	status = strings.TrimSpace(form.Get("Status"))
	if status == "" {
		status = strings.TrimSpace(form.Get("status"))
	}
	if raw := strings.TrimSpace(form.Get("amount")); raw != "" {
		amount, _ = strconv.ParseInt(raw, 10, 64)
	}
	if authority != "" {
		return authority, status, amount
	}

	var payload struct {
		Authority  string `json:"authority"`
		AuthorityU string `json:"Authority"`
		Status     string `json:"status"`
		StatusU    string `json:"Status"`
		Amount     int64  `json:"amount"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", "", 0
	}
	authority = firstNonEmpty(payload.Authority, payload.AuthorityU)
	status = firstNonEmpty(payload.Status, payload.StatusU)
	return authority, status, payload.Amount
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// verifySharedSecret accepts either an HMAC-SHA256 of the exact bytes that
// arrived or the shared secret itself, both compared in constant time. Gateways
// that sign their notifications use the first; those that only offer a secret
// URL use the second.
func verifySharedSecret(secret string, body []byte, headers map[string]string) bool {
	if signature := strings.TrimSpace(headers["signature"]); signature != "" {
		signature = strings.ToLower(strings.TrimPrefix(signature, "sha256="))
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		return hmac.Equal([]byte(signature), []byte(hex.EncodeToString(mac.Sum(nil))))
	}
	token := strings.TrimSpace(headers["token"])
	if token == "" {
		return false
	}
	return hmac.Equal([]byte(token), []byte(secret))
}
