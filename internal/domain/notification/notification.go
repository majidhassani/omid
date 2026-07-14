package notification

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type Notification struct {
	ID        uuid.UUID      `json:"id"`
	UserID    uuid.UUID      `json:"user_id"`
	Type      string         `json:"type"`
	Title     string         `json:"title"`
	Message   string         `json:"message"`
	Data      map[string]any `json:"data"`
	ReadAt    *time.Time     `json:"read_at,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

type Repository interface {
	Create(ctx context.Context, item *Notification) error
	ListByUser(ctx context.Context, userID uuid.UUID) ([]Notification, error)
	MarkRead(ctx context.Context, id, userID uuid.UUID) error
}

type BookingMessage struct {
	RecipientPhone string
	CustomerName   string
	ServiceName    string
	StartTime      time.Time
}

type Sender interface {
	SendBookingCreated(ctx context.Context, message BookingMessage) error
}
