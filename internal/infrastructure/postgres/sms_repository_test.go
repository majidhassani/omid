package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/sms"
)

func queueSentMessage(t *testing.T, ctx context.Context, repo *SMSRepository, providerMessageID string) uuid.UUID {
	t.Helper()
	now := time.Now().UTC()
	message := &sms.Message{
		ID:             uuid.New(),
		RecipientPhone: "+989121234567",
		Template:       sms.TemplateBookingConfirmedCustomer,
		Body:           "نوبت شما قطعی شد",
		Status:         sms.StatusPending,
		MaxAttempts:    3,
		ScheduledAt:    now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := repo.Enqueue(ctx, message); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = repo.db.Exec(context.Background(), "DELETE FROM sms_messages WHERE id=$1", message.ID)
	})
	if err := repo.MarkSent(ctx, message.ID, sms.Result{Provider: "kavenegar", ProviderMessageID: providerMessageID}, now); err != nil {
		t.Fatalf("mark sent: %v", err)
	}
	return message.ID
}

// TestDeliveryReceiptIsAppliedAndIdempotent proves the outbox records what the
// provider reported and that a replayed callback changes nothing further.
func TestDeliveryReceiptIsAppliedAndIdempotent(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewSMSRepository(pool)
	providerMessageID := "kv-" + uuid.NewString()[:12]
	id := queueSentMessage(t, ctx, repo, providerMessageID)

	receipt := sms.Receipt{
		Provider:          "kavenegar",
		ProviderMessageID: providerMessageID,
		ProviderStatus:    "DELIVERED",
		Delivered:         true,
		At:                time.Now().UTC(),
	}
	for attempt := 0; attempt < 3; attempt++ {
		matched, err := repo.ApplyReceipt(ctx, receipt)
		if err != nil {
			t.Fatalf("apply receipt: %v", err)
		}
		if !matched {
			t.Fatal("expected the receipt to match the message it names")
		}
	}

	var status, providerStatus string
	var deliveredAt *time.Time
	if err := pool.QueryRow(ctx,
		"SELECT status, provider_status, delivered_at FROM sms_messages WHERE id=$1", id).
		Scan(&status, &providerStatus, &deliveredAt); err != nil {
		t.Fatal(err)
	}
	if status != string(sms.StatusDelivered) || providerStatus != "DELIVERED" || deliveredAt == nil {
		t.Fatalf("unexpected stored state: status=%s provider_status=%s delivered_at=%v", status, providerStatus, deliveredAt)
	}
}

// TestDeliveryReceiptForAnUnknownMessageIsIgnored is the guard against a forged
// or misdirected callback touching anything.
func TestDeliveryReceiptForAnUnknownMessageIsIgnored(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewSMSRepository(pool)

	matched, err := repo.ApplyReceipt(ctx, sms.Receipt{
		Provider: "kavenegar", ProviderMessageID: "kv-" + uuid.NewString(), Delivered: true, At: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if matched {
		t.Fatal("a callback naming an unknown message must not match anything")
	}
}

// TestFailedReceiptRecordsTheProviderError keeps the operator view honest about
// what the vendor said.
func TestFailedReceiptRecordsTheProviderError(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewSMSRepository(pool)
	providerMessageID := "kv-" + uuid.NewString()[:12]
	id := queueSentMessage(t, ctx, repo, providerMessageID)

	if _, err := repo.ApplyReceipt(ctx, sms.Receipt{
		Provider: "kavenegar", ProviderMessageID: providerMessageID, ProviderStatus: "UNDELIVERED",
		Failed: true, FailureReason: "provider reported UNDELIVERED", At: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	var status, lastError string
	if err := pool.QueryRow(ctx, "SELECT status, last_error FROM sms_messages WHERE id=$1", id).
		Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	if status != string(sms.StatusFailed) || lastError == "" {
		t.Fatalf("expected a recorded failure, got status=%s last_error=%q", status, lastError)
	}
}
