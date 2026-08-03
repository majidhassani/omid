// Package sms holds the outbound SMS providers and the worker that drains the
// outbox. Vendors plug in behind the sms.Provider interface, so adding a real
// service means adding one adapter and one config value, with no change to any
// caller.
package sms

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	domainsms "github.com/majid/omid-booking/internal/domain/sms"
	"go.uber.org/zap"
)

// LogProvider pretends to deliver and records what it would have sent. It is
// the development default and must never be selected in production.
type LogProvider struct {
	log *zap.Logger
}

func NewLogProvider(log *zap.Logger) *LogProvider { return &LogProvider{log: log} }

func (p *LogProvider) Name() string { return "log" }

func (p *LogProvider) Send(ctx context.Context, phone, body string) (domainsms.Result, error) {
	_ = ctx
	if p.log != nil {
		// The body can carry a verification code, so only its length is logged.
		p.log.Info("sms not delivered: no provider configured",
			zap.String("recipient", maskPhone(phone)),
			zap.Int("body_length", len(body)))
	}
	return domainsms.Result{Provider: p.Name(), ProviderMessageID: uuid.NewString()}, nil
}

// UnavailableProvider fails every send. It is selected in production when no
// vendor is configured, so the outbox shows a clear reason instead of silently
// dropping messages.
type UnavailableProvider struct{}

func (p UnavailableProvider) Name() string { return "none" }

func (p UnavailableProvider) Send(ctx context.Context, phone, body string) (domainsms.Result, error) {
	_, _, _ = ctx, phone, body
	return domainsms.Result{}, fmt.Errorf("no SMS provider is configured; set SMS_PROVIDER and its credentials")
}

func maskPhone(phone string) string {
	if len(phone) <= 4 {
		return "****"
	}
	return "****" + phone[len(phone)-4:]
}
