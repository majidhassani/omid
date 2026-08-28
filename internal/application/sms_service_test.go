package application

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/sms"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

// stubDecoder stands in for a vendor adapter so the service can be tested
// without any HTTP traffic.
type stubDecoder struct {
	reports []sms.StatusReport
	err     error
	calls   int
}

func (d *stubDecoder) DecodeReceipts(body []byte, form url.Values) ([]sms.StatusReport, error) {
	d.calls++
	return d.reports, d.err
}

func newOutboxWithSentMessage(providerMessageID string) *fakeSMSRepo {
	outbox := &fakeSMSRepo{}
	outbox.messages = append(outbox.messages, sms.Message{
		ID:                uuid.New(),
		RecipientPhone:    "+989121234567",
		Template:          sms.TemplateBookingConfirmedCustomer,
		Status:            sms.StatusSent,
		Provider:          "kavenegar",
		ProviderMessageID: providerMessageID,
	})
	return outbox
}

func TestDeliveryCallbackIsRefusedWithoutASecret(t *testing.T) {
	svc := NewSMSService(newOutboxWithSentMessage("1"), SMSOptions{
		Provider: "kavenegar", Decoder: &stubDecoder{},
	})
	_, err := svc.RecordDeliveryReceipts(context.Background(), WebhookRequest{Token: "anything"})
	if apperror.CodeOf(err) != CodeWebhookNotConfigured {
		t.Fatalf("expected the endpoint to stay closed without a secret, got %v", err)
	}
}

func TestDeliveryCallbackRejectsAWrongToken(t *testing.T) {
	decoder := &stubDecoder{}
	svc := NewSMSService(newOutboxWithSentMessage("1"), SMSOptions{
		Provider: "kavenegar", Decoder: decoder, WebhookSecret: "s3cret",
	})
	_, err := svc.RecordDeliveryReceipts(context.Background(), WebhookRequest{Token: "guess"})
	if apperror.CodeOf(err) != CodeWebhookUnverified {
		t.Fatalf("expected the callback to be refused, got %v", err)
	}
	if decoder.calls != 0 {
		t.Fatal("an unverified callback must not even be parsed")
	}
}

func TestDeliveryCallbackRejectsAWrongSignature(t *testing.T) {
	svc := NewSMSService(newOutboxWithSentMessage("1"), SMSOptions{
		Provider: "kavenegar", Decoder: &stubDecoder{}, WebhookSecret: "s3cret",
	})
	_, err := svc.RecordDeliveryReceipts(context.Background(), WebhookRequest{
		Body: []byte(`[{"messageid":1,"status":10}]`), Signature: "sha256=deadbeef",
	})
	if apperror.CodeOf(err) != CodeWebhookUnverified {
		t.Fatalf("expected a bad signature to be refused, got %v", err)
	}
}

func TestDeliveryCallbackAcceptsAValidSignatureAndMarksDelivered(t *testing.T) {
	outbox := newOutboxWithSentMessage("8792343")
	svc := NewSMSService(outbox, SMSOptions{
		Provider: "kavenegar", WebhookSecret: "s3cret",
		Decoder: &stubDecoder{reports: []sms.StatusReport{
			{ProviderMessageID: "8792343", Outcome: sms.OutcomeDelivered, ProviderStatus: "DELIVERED"},
		}},
		Now: clock.Fixed(time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC)),
	})

	body := []byte(`[{"messageid":8792343,"status":10}]`)
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write(body)

	result, err := svc.RecordDeliveryReceipts(context.Background(), WebhookRequest{
		Body: body, Signature: "sha256=" + hex.EncodeToString(mac.Sum(nil)),
	})
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	if result.Received != 1 || result.Applied != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if outbox.messages[0].Status != sms.StatusDelivered {
		t.Fatalf("expected DELIVERED, got %s", outbox.messages[0].Status)
	}
	if outbox.messages[0].DeliveredAt == nil {
		t.Fatal("expected delivered_at to be recorded")
	}
}

// TestDeliveryCallbackIsIdempotent proves a provider retry re-states the same
// terminal status rather than doubling anything up.
func TestDeliveryCallbackIsIdempotent(t *testing.T) {
	outbox := newOutboxWithSentMessage("8792343")
	svc := NewSMSService(outbox, SMSOptions{
		Provider: "kavenegar", WebhookSecret: "s3cret",
		Decoder: &stubDecoder{reports: []sms.StatusReport{
			{ProviderMessageID: "8792343", Outcome: sms.OutcomeDelivered, ProviderStatus: "DELIVERED"},
		}},
	})
	request := WebhookRequest{Token: "s3cret"}
	for attempt := 0; attempt < 3; attempt++ {
		if _, err := svc.RecordDeliveryReceipts(context.Background(), request); err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
	}
	if len(outbox.messages) != 1 {
		t.Fatalf("a replayed callback must not add rows, got %d", len(outbox.messages))
	}
	if outbox.messages[0].Status != sms.StatusDelivered {
		t.Fatalf("expected the status to stay DELIVERED, got %s", outbox.messages[0].Status)
	}
}

// TestDeliveryCallbackIgnoresUnknownMessageIDs makes sure a forged report
// cannot flip the state of a message this system never sent.
func TestDeliveryCallbackIgnoresUnknownMessageIDs(t *testing.T) {
	outbox := newOutboxWithSentMessage("8792343")
	svc := NewSMSService(outbox, SMSOptions{
		Provider: "kavenegar", WebhookSecret: "s3cret",
		Decoder: &stubDecoder{reports: []sms.StatusReport{
			{ProviderMessageID: "does-not-exist", Outcome: sms.OutcomeFailed, ProviderStatus: "UNDELIVERED"},
		}},
	})
	result, err := svc.RecordDeliveryReceipts(context.Background(), WebhookRequest{Token: "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Applied != 0 {
		t.Fatalf("expected no message to match, got %d", result.Applied)
	}
	if outbox.messages[0].Status != sms.StatusSent {
		t.Fatalf("an unrelated message must be untouched, got %s", outbox.messages[0].Status)
	}
}

func TestOutboxListingIsAdminOnly(t *testing.T) {
	svc := NewSMSService(newOutboxWithSentMessage("1"), SMSOptions{Provider: "kavenegar"})
	if _, _, err := svc.ListOutbox(context.Background(), "BUSINESS_OWNER", sms.ListFilter{}); apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected the outbox to be admin-only, got %v", err)
	}
	messages, total, err := svc.ListOutbox(context.Background(), "ADMIN", sms.ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(messages) != 1 {
		t.Fatalf("expected one queued message, got %d", total)
	}
}

// TestOTPMessagesNeverLeaveTheCodeInAReminder is a guard against the outbox
// growing a template that leaks a verification code into a booking message.
func TestOTPBodyIsOnlyUsedByTheOTPTemplate(t *testing.T) {
	outbox := &fakeSMSRepo{}
	notifier := NewNotifier(nil, outbox, 3)
	notifier.OTP(context.Background(), "+989121234567", "54321", time.Now().Add(5*time.Minute))

	for _, message := range outbox.messages {
		if message.Template != sms.TemplateOTP {
			t.Fatalf("a verification code must only ride the OTP template, found %s", message.Template)
		}
	}
}
