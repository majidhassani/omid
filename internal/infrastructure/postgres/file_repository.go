package postgres

import (
	"context"
	"database/sql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/file"
)

type FileRepository struct{ db *pgxpool.Pool }

func NewFileRepository(db *pgxpool.Pool) *FileRepository { return &FileRepository{db: db} }

func (r *FileRepository) Create(ctx context.Context, item *file.File) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO uploaded_files (id, owner_id, storage_name, url, mime_type, width, height, size_bytes, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		item.ID, item.OwnerID, item.StorageName, item.URL, item.MimeType, item.Width, item.Height, item.SizeBytes, item.CreatedAt)
	return mapErr(err, "file not found")
}

func (r *FileRepository) FindByID(ctx context.Context, id uuid.UUID) (*file.File, error) {
	var item file.File
	var width, height sql.NullInt32
	err := r.db.QueryRow(ctx, `
		SELECT id, owner_id, storage_name, url, mime_type, width, height, size_bytes, created_at
		FROM uploaded_files WHERE id=$1`, id).
		Scan(&item.ID, &item.OwnerID, &item.StorageName, &item.URL, &item.MimeType, &width, &height, &item.SizeBytes, &item.CreatedAt)
	if err != nil {
		return nil, mapErr(err, "file not found")
	}
	item.Width = nullIntPtr(width)
	item.Height = nullIntPtr(height)
	return &item, nil
}
