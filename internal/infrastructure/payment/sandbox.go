package payment

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/billing"
)

// SandboxGateway settles nothing. It exists so the checkout and webhook flow
// can be exercised end to end without a merchant account, and it is refused in
// production the same way the log SMS provider is.
type SandboxGateway struct {
	// WebhookSecret authenticates the simulated notification, so even the
	// sandbox cannot be driven by an unauthenticated request.
	WebhookSecret string
	// ReturnURL is where the fake checkout page sends the customer back to.
	ReturnURL string
}

func (g SandboxGateway) Name() string { return "sandbox" }

func (g SandboxGateway) StartCheckout(ctx context.Context, payment billing.Payment, callbackURL string) (billing.CheckoutSession, error) {
	reference := "sandbox-" + uuid.NewString()
	target := strings.TrimSpace(callbackURL)
	if target == "" {
		target = g.ReturnURL
	}
	if target == "" {
		target = "http://localhost:8080/api/v1/payments/webhook"
	}
	// The redirect points straight back at the callback, so a developer can
	// complete a checkout by following one link.
	query := url.Values{}
	query.Set("Authority", reference)
	query.Set("Status", "OK")
	query.Set("amount", strconv.FormatInt(payment.AmountRial, 10))
	separator := "?"
	if strings.Contains(target, "?") {
		separator = "&"
	}
	return billing.CheckoutSession{Reference: reference, RedirectURL: target + separator + query.Encode()}, nil
}

func (g SandboxGateway) VerifyCallback(ctx context.Context, body []byte, form url.Values, headers map[string]string) (billing.GatewayCallback, error) {
	if strings.TrimSpace(g.WebhookSecret) == "" {
		return billing.GatewayCallback{}, fmt.Errorf("sandbox: PAYMENT_WEBHOOK_SECRET is not configured")
	}
	if !verifySharedSecret(g.WebhookSecret, body, headers) {
		return billing.GatewayCallback{}, fmt.Errorf("sandbox: the notification could not be verified")
	}
	authority, status, amount := readCallbackFields(body, form)
	if authority == "" {
		return billing.GatewayCallback{}, fmt.Errorf("sandbox: the notification named no authority")
	}
	if !strings.EqualFold(status, "OK") {
		return billing.GatewayCallback{Reference: authority, Succeeded: false, Reason: "cancelled at the sandbox gateway"}, nil
	}
	callback := billing.GatewayCallback{
		Reference: authority,
		PaymentID: "sandbox-ref-" + authority,
		Succeeded: true,
	}
	if amount > 0 {
		callback.Amount = &amount
	}
	return callback, nil
}

// compile-time proof that both adapters satisfy the port.
var (
	_ billing.Gateway = SandboxGateway{}
	_ billing.Gateway = (*ZarinpalGateway)(nil)
)
