// Package stats holds the aggregate figures the owner and superadmin
// dashboards display. The counting happens in the database rather than by
// paging rows into memory, so a busy business reads as fast as a quiet one.
package stats

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// BookingCounts breaks a range down by status. A cancelled appointment and a
// completed one mean very different things to an owner, so they never share a
// bucket.
type BookingCounts struct {
	Total               int `json:"total"`
	Pending             int `json:"pending"`
	Confirmed           int `json:"confirmed"`
	Completed           int `json:"completed"`
	CancelledByCustomer int `json:"cancelled_by_customer"`
	CancelledByBusiness int `json:"cancelled_by_business"`
	NoShow              int `json:"no_show"`
	// Upcoming counts the confirmed appointments that have not happened yet.
	Upcoming int `json:"upcoming"`
}

// ServiceCount is how often one service was booked in the range.
type ServiceCount struct {
	ServiceID uuid.UUID `json:"service_id"`
	Name      string    `json:"name"`
	Count     int       `json:"count"`
}

// BusinessSummary is the owner dashboard figure set for one date range.
type BusinessSummary struct {
	From     time.Time     `json:"from"`
	To       time.Time     `json:"to"`
	Bookings BookingCounts `json:"bookings"`
	// RevenueRials is the list price of the completed appointments in the
	// range. It is an indication rather than an accounting figure: it knows
	// nothing about discounts or money settled outside the system.
	RevenueRials   int64          `json:"revenue_rials"`
	TopServices    []ServiceCount `json:"top_services"`
	AverageRating  float64        `json:"average_rating"`
	ReviewCount    int            `json:"review_count"`
	ActiveStaff    int            `json:"active_staff"`
	ActiveServices int            `json:"active_services"`
}

// BusinessStatusCounts is the platform's view of its businesses.
type BusinessStatusCounts struct {
	Total     int `json:"total"`
	Active    int `json:"active"`
	Pending   int `json:"pending"`
	Inactive  int `json:"inactive"`
	Published int `json:"published"`
}

// RevenueCounts is what the platform itself earned in the range.
type RevenueCounts struct {
	SucceededPayments int   `json:"succeeded_payments"`
	FailedPayments    int   `json:"failed_payments"`
	GrossRials        int64 `json:"gross_rials"`
}

// PlatformSummary is the superadmin dashboard figure set.
type PlatformSummary struct {
	From                time.Time            `json:"from"`
	To                  time.Time            `json:"to"`
	Businesses          BusinessStatusCounts `json:"businesses"`
	Bookings            BookingCounts        `json:"bookings"`
	Revenue             RevenueCounts        `json:"revenue"`
	ActiveSubscriptions int                  `json:"active_subscriptions"`
	Users               int                  `json:"users"`
	NewUsers            int                  `json:"new_users"`
}

type Repository interface {
	// BusinessSummary aggregates one business over one range. The instant is
	// passed in so "upcoming" is measured against the caller's clock.
	BusinessSummary(ctx context.Context, businessID uuid.UUID, from, to, now time.Time) (*BusinessSummary, error)
	PlatformSummary(ctx context.Context, from, to, now time.Time) (*PlatformSummary, error)
}
