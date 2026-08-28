package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type AuditRepository struct{ db *pgxpool.Pool }

func NewAuditRepository(db *pgxpool.Pool) *AuditRepository { return &AuditRepository{db: db} }

func (r *AuditRepository) Record(ctx context.Context, event *audit.Event) error {
	metadata, err := json.Marshal(event.Metadata)
	if err != nil {
		metadata = []byte("{}")
	}
	_, err = r.db.Exec(ctx, `
		INSERT INTO audit_events (id, actor_id, actor_role, action, entity_type, entity_id, business_id,
			metadata, client_ip, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		event.ID, ptrUUIDValue(event.ActorID), event.ActorRole, event.Action, event.EntityType,
		ptrUUIDValue(event.EntityID), ptrUUIDValue(event.BusinessID), metadata, event.ClientIP, event.CreatedAt)
	return mapErr(err, "audit event not recorded")
}

func (r *AuditRepository) List(ctx context.Context, filter audit.ListFilter) ([]audit.Event, int, error) {
	page := filter.Pagination
	if page.PerPage == 0 {
		page = pagination.New(0, 0)
	}
	conditions := []string{"1=1"}
	args := []any{}
	if filter.BusinessID != nil {
		args = append(args, *filter.BusinessID)
		conditions = append(conditions, fmt.Sprintf("business_id = $%d", len(args)))
	}
	if filter.ActorID != nil {
		args = append(args, *filter.ActorID)
		conditions = append(conditions, fmt.Sprintf("actor_id = $%d", len(args)))
	}
	if filter.Action != nil {
		args = append(args, string(*filter.Action))
		conditions = append(conditions, fmt.Sprintf("action = $%d", len(args)))
	}
	if filter.EntityType != nil {
		args = append(args, string(*filter.EntityType))
		conditions = append(conditions, fmt.Sprintf("entity_type = $%d", len(args)))
	}
	if filter.From != nil {
		args = append(args, *filter.From)
		conditions = append(conditions, fmt.Sprintf("created_at >= $%d", len(args)))
	}
	if filter.To != nil {
		args = append(args, *filter.To)
		conditions = append(conditions, fmt.Sprintf("created_at <= $%d", len(args)))
	}
	where := " WHERE " + strings.Join(conditions, " AND ")

	var total int
	if err := r.db.QueryRow(ctx, "SELECT count(*) FROM audit_events"+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err, "audit events not found")
	}
	args = append(args, page.Limit(), page.Offset())
	query := `SELECT id, actor_id::text, actor_role, action, entity_type, entity_id::text, business_id::text,
		metadata, client_ip, created_at FROM audit_events` + where +
		fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, mapErr(err, "audit events not found")
	}
	defer rows.Close()
	events := []audit.Event{}
	for rows.Next() {
		var event audit.Event
		var actorID, entityID, businessID sql.NullString
		var metadata []byte
		if err := rows.Scan(&event.ID, &actorID, &event.ActorRole, &event.Action, &event.EntityType,
			&entityID, &businessID, &metadata, &event.ClientIP, &event.CreatedAt); err != nil {
			return nil, 0, mapErr(err, "audit events not found")
		}
		event.ActorID = nullUUIDPtr(actorID)
		event.EntityID = nullUUIDPtr(entityID)
		event.BusinessID = nullUUIDPtr(businessID)
		event.Metadata = map[string]any{}
		_ = json.Unmarshal(metadata, &event.Metadata)
		events = append(events, event)
	}
	return events, total, mapErr(rows.Err(), "audit events not found")
}
