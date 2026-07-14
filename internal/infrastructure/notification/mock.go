package notification

import (
	"context"

	domain "github.com/majid/omid-booking/internal/domain/notification"
)

// MockSender deliberately performs no external I/O until an SMS provider is configured.
type MockSender struct{}

func NewMockSender() MockSender { return MockSender{} }

func (MockSender) SendBookingCreated(context.Context, domain.BookingMessage) error { return nil }
