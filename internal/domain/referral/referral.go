package referral

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type Referral struct {
	ID              uuid.UUID `json:"id"`
	SenderUserID    uuid.UUID `json:"sender_user_id"`
	BusinessID      uuid.UUID `json:"business_id"`
	ReceiverName    string    `json:"receiver_name"`
	ReceiverContact string    `json:"receiver_contact"`
	Message         string    `json:"message"`
	ReferralCode    string    `json:"referral_code"`
	CreatedAt       time.Time `json:"created_at"`
}

func New(senderUserID, businessID uuid.UUID, receiverName, receiverContact, message, code string, now time.Time) (*Referral, error) {
	if senderUserID == uuid.Nil || businessID == uuid.Nil {
		return nil, apperror.New(apperror.Invalid, "sender and business ids are required")
	}
	code = strings.TrimSpace(strings.ToUpper(code))
	if code == "" {
		return nil, apperror.New(apperror.Invalid, "referral code is required")
	}
	return &Referral{
		ID:              uuid.New(),
		SenderUserID:    senderUserID,
		BusinessID:      businessID,
		ReceiverName:    strings.TrimSpace(receiverName),
		ReceiverContact: strings.TrimSpace(receiverContact),
		Message:         strings.TrimSpace(message),
		ReferralCode:    code,
		CreatedAt:       now.UTC(),
	}, nil
}

type Repository interface {
	Create(ctx context.Context, referral *Referral) error
	CodeExists(ctx context.Context, code string) (bool, error)
	List(ctx context.Context, page pagination.Page) ([]Referral, int, error)
}
