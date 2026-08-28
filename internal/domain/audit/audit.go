// Package audit records who changed what. It is deliberately append-only: an
// audit trail that can be edited is not a trail.
package audit

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

// Action names one recorded change. The values are stable strings so a log
// query written today keeps working.
type Action string

const (
	ActionAvailabilityReplaced Action = "AVAILABILITY_REPLACED"
	ActionAvailabilityDateSet  Action = "AVAILABILITY_DATE_SET"
	ActionAvailabilityDateCle  Action = "AVAILABILITY_DATE_CLEARED"
	ActionBookingCreated       Action = "BOOKING_CREATED"
	ActionBookingStatusChanged Action = "BOOKING_STATUS_CHANGED"
	ActionBusinessPublished    Action = "BUSINESS_PUBLISHED"
	ActionBusinessUnpublished  Action = "BUSINESS_UNPUBLISHED"
	ActionBusinessStatusSet    Action = "ADMIN_BUSINESS_STATUS_SET"
	ActionReviewStatusSet      Action = "ADMIN_REVIEW_STATUS_SET"
	ActionStaffArchived        Action = "STAFF_ARCHIVED"
	ActionStaffUpdated         Action = "STAFF_UPDATED"
	ActionPaymentStarted       Action = "PAYMENT_STARTED"
	ActionPaymentSucceeded     Action = "PAYMENT_SUCCEEDED"
	ActionPaymentFailed        Action = "PAYMENT_FAILED"
	ActionSubscriptionGranted  Action = "SUBSCRIPTION_GRANTED"
	ActionPromoRedeemed        Action = "PROMO_REDEEMED"
)

// EntityType names what the action happened to.
type EntityType string

const (
	EntityBusiness     EntityType = "BUSINESS"
	EntityBooking      EntityType = "BOOKING"
	EntityStaff        EntityType = "STAFF"
	EntityReview       EntityType = "REVIEW"
	EntityPayment      EntityType = "PAYMENT"
	EntitySubscription EntityType = "SUBSCRIPTION"
	EntityPromoCode    EntityType = "PROMO_CODE"
)

// Event is one recorded change.
type Event struct {
	ID         uuid.UUID      `json:"id"`
	ActorID    *uuid.UUID     `json:"actor_id,omitempty"`
	ActorRole  string         `json:"actor_role"`
	Action     Action         `json:"action"`
	EntityType EntityType     `json:"entity_type"`
	EntityID   *uuid.UUID     `json:"entity_id,omitempty"`
	BusinessID *uuid.UUID     `json:"business_id,omitempty"`
	Metadata   map[string]any `json:"metadata"`
	ClientIP   string         `json:"client_ip,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

// ListFilter narrows the trail for the admin view.
type ListFilter struct {
	BusinessID *uuid.UUID
	ActorID    *uuid.UUID
	Action     *Action
	EntityType *EntityType
	From       *time.Time
	To         *time.Time
	Pagination pagination.Page
}

type Repository interface {
	// Record appends one event. It never fails the operation it describes:
	// callers log the error and carry on.
	Record(ctx context.Context, event *Event) error
	List(ctx context.Context, filter ListFilter) ([]Event, int, error)
}
