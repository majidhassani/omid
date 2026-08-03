package file

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// File is an uploaded image recorded so other resources can reference it by id
// instead of embedding binary data or a bare URL.
type File struct {
	ID          uuid.UUID `json:"file_id"`
	OwnerID     uuid.UUID `json:"-"`
	StorageName string    `json:"-"`
	URL         string    `json:"url"`
	MimeType    string    `json:"mime_type"`
	Width       *int      `json:"width"`
	Height      *int      `json:"height"`
	SizeBytes   int64     `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
}

type Repository interface {
	Create(ctx context.Context, item *File) error
	FindByID(ctx context.Context, id uuid.UUID) (*File, error)
}
