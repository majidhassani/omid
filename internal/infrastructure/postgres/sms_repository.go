package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/sms"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type SMSRepository struct{ db *pgxpool.Pool }

func NewSMSRepository(db *pgxpool.Pool) *SMSRepository { return &SMSRepository{db: db} }

// Enqueue stores a message for later delivery. A duplicate dedupe key is not an
// error: the message is already queued, which is exactly what the caller wants.
func (r *SMSRepository) Enqueue(ctx context.Context, message *sms.Message) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO sms_messages (id, recipient_phone, template, body, status, attempts, max_attempts,
			scheduled_at, business_id, booking_id, dedupe_key, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		message.ID, message.RecipientPhone, message.Template, message.Body, message.Status, message.Attempts,
		message.MaxAttempts, message.ScheduledAt, ptrUUIDValue(message.BusinessID), ptrUUIDValue(message.BookingID),
		nullableText(message.DedupeKey), message.CreatedAt, message.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return nil
	}
	return mapErr(err, "sms message not found")
}

// ClaimDue locks the messages that are ready to send. SKIP LOCKED lets several
// dispatchers share one queue without handing the same message to both.
func (r *SMSRepository) ClaimDue(ctx context.Context, now time.Time, limit int) ([]sms.Message, error) {
	rows, err := r.db.Query(ctx, `
		WITH due AS (
			SELECT id FROM sms_messages
			WHERE status='PENDING' AND scheduled_at <= $1
			ORDER BY scheduled_at
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		UPDATE sms_messages m
		SET attempts = m.attempts + 1, updated_at = now()
		FROM due
		WHERE m.id = due.id
		RETURNING m.id, m.recipient_phone, m.template, m.body, m.status, m.attempts, m.max_attempts,
			m.scheduled_at, m.sent_at, m.last_error, m.provider, m.provider_message_id,
			m.provider_status, m.delivered_at,
			m.business_id::text, m.booking_id::text, m.created_at, m.updated_at`, now, limit)
	if err != nil {
		return nil, mapErr(err, "sms messages not found")
	}
	defer rows.Close()
	messages := []sms.Message{}
	for rows.Next() {
		message, err := scanSMS(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, *message)
	}
	return messages, mapErr(rows.Err(), "sms messages not found")
}

func (r *SMSRepository) MarkSent(ctx context.Context, id uuid.UUID, result sms.Result, at time.Time) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE sms_messages
		SET status='SENT', sent_at=$2, provider=$3, provider_message_id=$4, last_error='', updated_at=now()
		WHERE id=$1`, id, at, result.Provider, result.ProviderMessageID)
	return execOne(tag, err, "sms message not found")
}

// MarkFailed records why a send failed. A nil retryAt gives up for good so the
// outbox shows the terminal failure instead of retrying forever.
func (r *SMSRepository) MarkFailed(ctx context.Context, id uuid.UUID, reason string, retryAt *time.Time) error {
	if retryAt == nil {
		tag, err := r.db.Exec(ctx,
			"UPDATE sms_messages SET status='FAILED', last_error=$2, updated_at=now() WHERE id=$1", id, reason)
		return execOne(tag, err, "sms message not found")
	}
	tag, err := r.db.Exec(ctx,
		"UPDATE sms_messages SET status='PENDING', scheduled_at=$2, last_error=$3, updated_at=now() WHERE id=$1",
		id, *retryAt, reason)
	return execOne(tag, err, "sms message not found")
}

// CancelForBooking drops queued messages that no longer make sense, such as a
// reminder for an appointment that was cancelled.
func (r *SMSRepository) CancelForBooking(ctx context.Context, bookingID uuid.UUID, templates []sms.Template) error {
	values := make([]string, 0, len(templates))
	for _, template := range templates {
		values = append(values, string(template))
	}
	_, err := r.db.Exec(ctx, `
		UPDATE sms_messages SET status='CANCELLED', updated_at=now()
		WHERE booking_id=$1 AND status='PENDING' AND (cardinality($2::text[]) = 0 OR template = ANY($2::text[]))`,
		bookingID, values)
	return mapErr(err, "sms messages not found")
}

func (r *SMSRepository) ListByBooking(ctx context.Context, bookingID uuid.UUID) ([]sms.Message, error) {
	rows, err := r.db.Query(ctx, smsSelect()+" WHERE booking_id=$1 ORDER BY created_at", bookingID)
	if err != nil {
		return nil, mapErr(err, "sms messages not found")
	}
	defer rows.Close()
	messages := []sms.Message{}
	for rows.Next() {
		message, err := scanSMS(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, *message)
	}
	return messages, mapErr(rows.Err(), "sms messages not found")
}

// ApplyReceipt records what a provider callback reported about a message it
// accepted earlier. The lookup is keyed on the provider's own id, so a callback
// naming an unknown message changes nothing and is reported as unmatched.
func (r *SMSRepository) ApplyReceipt(ctx context.Context, receipt sms.Receipt) (bool, error) {
	id := strings.TrimSpace(receipt.ProviderMessageID)
	if id == "" {
		return false, nil
	}
	at := receipt.At
	if at.IsZero() {
		at = time.Now()
	}
	at = at.UTC()

	// A delivered or failed message is terminal; anything else only records the
	// vendor's latest word without disturbing a pending retry.
	tag, err := r.db.Exec(ctx, `
		UPDATE sms_messages
		SET provider_status = $3,
			delivered_at = CASE WHEN $4 THEN $6 ELSE delivered_at END,
			status = CASE
				WHEN $4 THEN 'DELIVERED'
				WHEN $5 THEN 'FAILED'
				ELSE status
			END,
			last_error = CASE WHEN $5 THEN $7 ELSE last_error END,
			updated_at = now()
		WHERE provider_message_id = $1
		AND ($2 = '' OR provider = $2)
		AND status <> 'CANCELLED'`,
		id, receipt.Provider, receipt.ProviderStatus, receipt.Delivered, receipt.Failed, at, receipt.FailureReason)
	if err != nil {
		return false, mapErr(err, "sms message not found")
	}
	return tag.RowsAffected() > 0, nil
}

// List is the operator view of the outbox: delivery state, provider error, and
// retry count for every queued message.
func (r *SMSRepository) List(ctx context.Context, filter sms.ListFilter) ([]sms.Message, int, error) {
	page := filter.Pagination
	if page.PerPage == 0 {
		page = pagination.New(0, 0)
	}
	conditions := []string{"1=1"}
	args := []any{}
	if filter.Status != nil {
		args = append(args, string(*filter.Status))
		conditions = append(conditions, fmt.Sprintf("status = $%d", len(args)))
	}
	if filter.Template != nil {
		args = append(args, string(*filter.Template))
		conditions = append(conditions, fmt.Sprintf("template = $%d", len(args)))
	}
	if filter.BusinessID != nil {
		args = append(args, *filter.BusinessID)
		conditions = append(conditions, fmt.Sprintf("business_id = $%d", len(args)))
	}
	where := " WHERE " + strings.Join(conditions, " AND ")

	var total int
	if err := r.db.QueryRow(ctx, "SELECT count(*) FROM sms_messages"+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err, "sms messages not found")
	}
	args = append(args, page.Limit(), page.Offset())
	query := smsSelect() + where +
		fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, mapErr(err, "sms messages not found")
	}
	defer rows.Close()
	messages := []sms.Message{}
	for rows.Next() {
		message, err := scanSMS(rows)
		if err != nil {
			return nil, 0, err
		}
		messages = append(messages, *message)
	}
	return messages, total, mapErr(rows.Err(), "sms messages not found")
}

func smsSelect() string {
	return `SELECT id, recipient_phone, template, body, status, attempts, max_attempts, scheduled_at, sent_at,
		last_error, provider, provider_message_id, provider_status, delivered_at,
		business_id::text, booking_id::text, created_at, updated_at
		FROM sms_messages`
}

func scanSMS(row scanner) (*sms.Message, error) {
	var message sms.Message
	var sentAt, deliveredAt sql.NullTime
	var businessID, bookingID sql.NullString
	if err := row.Scan(&message.ID, &message.RecipientPhone, &message.Template, &message.Body, &message.Status,
		&message.Attempts, &message.MaxAttempts, &message.ScheduledAt, &sentAt, &message.LastError,
		&message.Provider, &message.ProviderMessageID, &message.ProviderStatus, &deliveredAt, &businessID, &bookingID,
		&message.CreatedAt, &message.UpdatedAt); err != nil {
		return nil, mapErr(err, "sms message not found")
	}
	message.SentAt = nullTimePtr(sentAt)
	message.DeliveredAt = nullTimePtr(deliveredAt)
	message.BusinessID = nullUUIDPtr(businessID)
	message.BookingID = nullUUIDPtr(bookingID)
	return &message, nil
}
