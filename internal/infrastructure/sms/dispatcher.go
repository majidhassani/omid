package sms

import (
	"context"
	"time"

	domainsms "github.com/majid/omid-booking/internal/domain/sms"
	"go.uber.org/zap"
)

// Dispatcher drains the outbox in the background. Delivery is deliberately
// separate from the request that queued the message, so a slow or failing
// provider never delays or rolls back a booking.
type Dispatcher struct {
	repository domainsms.Repository
	provider   domainsms.Provider
	log        *zap.Logger
	interval   time.Duration
	batchSize  int
	sendGrace  time.Duration
	now        func() time.Time
}

type DispatcherOptions struct {
	Interval  time.Duration
	BatchSize int
	// SendTimeout bounds a single provider call.
	SendTimeout time.Duration
}

func NewDispatcher(repository domainsms.Repository, provider domainsms.Provider, log *zap.Logger, options DispatcherOptions) *Dispatcher {
	if options.Interval <= 0 {
		options.Interval = 10 * time.Second
	}
	if options.BatchSize <= 0 {
		options.BatchSize = 20
	}
	if options.SendTimeout <= 0 {
		options.SendTimeout = 15 * time.Second
	}
	return &Dispatcher{
		repository: repository,
		provider:   provider,
		log:        log,
		interval:   options.Interval,
		batchSize:  options.BatchSize,
		sendGrace:  options.SendTimeout,
		now:        time.Now,
	}
}

// Run drains the outbox until the context is cancelled.
func (d *Dispatcher) Run(ctx context.Context) {
	if d == nil || d.repository == nil || d.provider == nil {
		return
	}
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := d.DrainOnce(ctx); err != nil && d.log != nil {
				d.log.Warn("sms dispatch failed", zap.Error(err))
			}
		}
	}
}

// DrainOnce sends every message that is currently due. It is exported so tests
// and operational tooling can flush the queue without waiting for a tick.
func (d *Dispatcher) DrainOnce(ctx context.Context) error {
	messages, err := d.repository.ClaimDue(ctx, d.now().UTC(), d.batchSize)
	if err != nil {
		return err
	}
	for _, message := range messages {
		d.deliver(ctx, message)
	}
	return nil
}

func (d *Dispatcher) deliver(ctx context.Context, message domainsms.Message) {
	sendCtx, cancel := context.WithTimeout(ctx, d.sendGrace)
	defer cancel()

	result, err := d.provider.Send(sendCtx, message.RecipientPhone, message.Body)
	if err == nil {
		if markErr := d.repository.MarkSent(ctx, message.ID, result, d.now().UTC()); markErr != nil && d.log != nil {
			d.log.Warn("could not record sms delivery", zap.String("message_id", message.ID.String()), zap.Error(markErr))
		}
		return
	}

	// Attempts were already incremented when the message was claimed.
	var retryAt *time.Time
	if message.Attempts < message.MaxAttempts {
		next := d.now().UTC().Add(backoff(message.Attempts))
		retryAt = &next
	}
	if markErr := d.repository.MarkFailed(ctx, message.ID, err.Error(), retryAt); markErr != nil && d.log != nil {
		d.log.Warn("could not record sms failure", zap.String("message_id", message.ID.String()), zap.Error(markErr))
	}
	if d.log != nil {
		d.log.Warn("sms delivery failed",
			zap.String("message_id", message.ID.String()),
			zap.String("template", string(message.Template)),
			zap.Int("attempt", message.Attempts),
			zap.Bool("will_retry", retryAt != nil),
			zap.Error(err))
	}
}

// backoff grows the delay with each attempt: 1, 2, 4, 8 minutes, capped.
func backoff(attempt int) time.Duration {
	delay := time.Minute
	for index := 1; index < attempt && delay < 30*time.Minute; index++ {
		delay *= 2
	}
	if delay > 30*time.Minute {
		delay = 30 * time.Minute
	}
	return delay
}
