package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/favorite"
	"github.com/majid/omid-booking/internal/domain/notification"
	"github.com/majid/omid-booking/internal/domain/otp"
	"github.com/majid/omid-booking/internal/domain/referral"
	"github.com/majid/omid-booking/internal/domain/review"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type scanner interface {
	Scan(dest ...any) error
}

// prefixedScanner lets a row that starts with extra columns reuse an existing
// scan helper for the trailing ones.
type prefixedScanner struct {
	rows   scanner
	prefix []any
}

func (s prefixedScanner) Scan(dest ...any) error {
	return s.rows.Scan(append(append([]any{}, s.prefix...), dest...)...)
}

func mapErr(err error, notFoundMessage string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return apperror.New(apperror.NotFound, notFoundMessage)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return apperror.New(apperror.Conflict, "resource already exists")
		case "23P01":
			return apperror.New(apperror.Conflict, "booking conflicts with an existing booking")
		case "23503":
			return apperror.New(apperror.Invalid, "referenced resource does not exist")
		case "23502", "23514":
			return apperror.New(apperror.Invalid, "invalid or missing field value")
		}
	}
	return apperror.Wrap(apperror.Internal, "database operation failed", err)
}

func execOne(tag pgconn.CommandTag, err error, notFoundMessage string) error {
	if err != nil {
		return mapErr(err, notFoundMessage)
	}
	if tag.RowsAffected() == 0 {
		return apperror.New(apperror.NotFound, notFoundMessage)
	}
	return nil
}

func encodeWeeklyHours(hours []common.WeeklyHours) ([]byte, error) {
	if len(hours) == 0 {
		hours = common.DefaultWeeklyHours()
	}
	return json.Marshal(hours)
}

// decodeWeeklyHours reads the stored schedule. It also understands the legacy
// single-interval shape so a row written before migration 000005 (or by an
// older deployment during a rollout) still resolves correctly.
func decodeWeeklyHours(raw []byte) []common.WeeklyHours {
	if len(raw) == 0 {
		return common.DefaultWeeklyHours()
	}
	var hours []common.WeeklyHours
	if err := json.Unmarshal(raw, &hours); err == nil && len(hours) > 0 && hasPeriods(hours) {
		return hours
	}
	var legacy []common.WorkingPeriod
	if err := json.Unmarshal(raw, &legacy); err == nil && len(legacy) > 0 {
		return common.WeeklyFromLegacy(legacy)
	}
	if len(hours) > 0 {
		return hours
	}
	return common.DefaultWeeklyHours()
}

func hasPeriods(hours []common.WeeklyHours) bool {
	for _, day := range hours {
		if day.Closed || len(day.Periods) > 0 {
			return true
		}
	}
	return false
}

func encodeBookingSettings(settings common.BookingSettings) ([]byte, error) {
	return json.Marshal(settings)
}

func decodeBookingSettings(raw []byte) common.BookingSettings {
	settings := common.DefaultBookingSettings()
	if len(raw) == 0 {
		return settings
	}
	_ = json.Unmarshal(raw, &settings)
	if settings.BookingHorizonDays <= 0 {
		settings.BookingHorizonDays = common.DefaultBookingSettings().BookingHorizonDays
	}
	return settings
}

func encodeThemeColors(colors business.ThemeColors) ([]byte, error) {
	if colors.Primary == "" || colors.Secondary == "" || colors.Accent == "" {
		colors = business.DefaultThemeColors()
	}
	return json.Marshal(colors)
}

func decodeThemeColors(raw []byte) business.ThemeColors {
	colors := business.DefaultThemeColors()
	if len(raw) == 0 {
		return colors
	}
	_ = json.Unmarshal(raw, &colors)
	return colors
}

func encodeBranding(branding business.Branding) ([]byte, error) {
	if branding.SocialLinks == nil {
		branding.SocialLinks = []business.SocialLink{}
	}
	return json.Marshal(branding)
}

func decodeBranding(raw []byte) business.Branding {
	branding := business.DefaultBranding()
	if len(raw) == 0 {
		return branding
	}
	if err := json.Unmarshal(raw, &branding); err != nil {
		return business.DefaultBranding()
	}
	if branding.SocialLinks == nil {
		branding.SocialLinks = []business.SocialLink{}
	}
	return branding
}

func nullIntPtr(value sql.NullInt32) *int {
	if !value.Valid {
		return nil
	}
	converted := int(value.Int32)
	return &converted
}

func nullTimePtr(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time
	return &t
}

func nullUUIDPtr(value sql.NullString) *uuid.UUID {
	if !value.Valid || value.String == "" {
		return nil
	}
	id, err := uuid.Parse(value.String)
	if err != nil {
		return nil
	}
	return &id
}

func ptrUUIDValue(id *uuid.UUID) any {
	if id == nil {
		return nil
	}
	return *id
}

func nullableText(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

type UserRepository struct {
	db *pgxpool.Pool
}

func NewUserRepository(db *pgxpool.Pool) *UserRepository {
	return &UserRepository{db: db}
}

func (r *UserRepository) Create(ctx context.Context, u *user.User) error {
	query := `
		INSERT INTO users (id, username, phone, password_hash, full_name, role, phone_verified_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`
	_, err := r.db.Exec(ctx, query, u.ID, strings.ToLower(u.Username), nullableText(u.Phone), u.PasswordHash, u.FullName, u.Role, u.PhoneVerifiedAt, u.CreatedAt, u.UpdatedAt)
	return mapErr(err, "user not found")
}

func (r *UserRepository) FindByID(ctx context.Context, id uuid.UUID) (*user.User, error) {
	query := `
		SELECT id, username, phone, password_hash, full_name, role, phone_verified_at, created_at, updated_at, deleted_at
		FROM users WHERE id = $1 AND deleted_at IS NULL`
	return scanUser(r.db.QueryRow(ctx, query, id))
}

func (r *UserRepository) FindByUsername(ctx context.Context, username string) (*user.User, error) {
	query := `
		SELECT id, username, phone, password_hash, full_name, role, phone_verified_at, created_at, updated_at, deleted_at
		FROM users WHERE lower(username) = lower($1) AND deleted_at IS NULL`
	return scanUser(r.db.QueryRow(ctx, query, username))
}

func (r *UserRepository) FindByPhone(ctx context.Context, phone string) (*user.User, error) {
	query := `SELECT id, username, phone, password_hash, full_name, role, phone_verified_at, created_at, updated_at, deleted_at
		FROM users WHERE lower(phone)=lower($1) AND deleted_at IS NULL`
	return scanUser(r.db.QueryRow(ctx, query, phone))
}

func (r *UserRepository) UpdateOTPProfile(ctx context.Context, id uuid.UUID, fullName string, verifiedAt time.Time) error {
	tag, err := r.db.Exec(ctx, `UPDATE users SET full_name=CASE WHEN $2='' THEN full_name ELSE $2 END,
		phone_verified_at=$3, updated_at=now() WHERE id=$1 AND deleted_at IS NULL`, id, strings.TrimSpace(fullName), verifiedAt)
	return execOne(tag, err, "user not found")
}

func (r *UserRepository) List(ctx context.Context, filter user.ListFilter) ([]user.User, int, error) {
	page := filter.Pagination
	if page.PerPage == 0 {
		page = pagination.New(0, 0)
	}
	conditions := []string{"deleted_at IS NULL"}
	args := []any{}
	if filter.Role != nil {
		args = append(args, *filter.Role)
		conditions = append(conditions, fmt.Sprintf("role = $%d", len(args)))
	}
	if pattern := searchPattern(filter.Search); pattern != "" {
		args = append(args, pattern)
		conditions = append(conditions, fmt.Sprintf(
			"(username ILIKE $%d OR full_name ILIKE $%d OR COALESCE(phone, '') ILIKE $%d)",
			len(args), len(args), len(args)))
	}
	where := "WHERE " + strings.Join(conditions, " AND ")
	var total int
	if err := r.db.QueryRow(ctx, "SELECT count(*) FROM users "+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err, "users not found")
	}
	order := resolveSort(filter.Sort, map[string]string{
		"created_at": "created_at", "username": "lower(username)",
		"full_name": "lower(full_name)", "role": "role",
	}, "created_at DESC")
	args = append(args, page.Limit(), page.Offset())
	query := fmt.Sprintf(`
		SELECT id, username, phone, password_hash, full_name, role, phone_verified_at, created_at, updated_at, deleted_at
		FROM users %s ORDER BY %s LIMIT $%d OFFSET $%d`, where, order, len(args)-1, len(args))
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, mapErr(err, "users not found")
	}
	defer rows.Close()
	users := []user.User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, err
		}
		users = append(users, *u)
	}
	return users, total, mapErr(rows.Err(), "users not found")
}

func scanUser(row scanner) (*user.User, error) {
	var u user.User
	var phone sql.NullString
	var verifiedAt, deletedAt sql.NullTime
	if err := row.Scan(&u.ID, &u.Username, &phone, &u.PasswordHash, &u.FullName, &u.Role, &verifiedAt, &u.CreatedAt, &u.UpdatedAt, &deletedAt); err != nil {
		return nil, mapErr(err, "user not found")
	}
	u.DeletedAt = nullTimePtr(deletedAt)
	u.Phone = phone.String
	u.PhoneVerifiedAt = nullTimePtr(verifiedAt)
	return &u, nil
}

type BusinessRepository struct {
	db *pgxpool.Pool
}

func NewBusinessRepository(db *pgxpool.Pool) *BusinessRepository {
	return &BusinessRepository{db: db}
}

func (r *BusinessRepository) Create(ctx context.Context, b *business.Business) error {
	documents, err := encodeBusinessDocuments(b)
	if err != nil {
		return err
	}
	query := `
		INSERT INTO businesses (
			id, owner_id, slug, name, description, category, address, latitude, longitude, phone,
			logo_file_id, theme_colors, branding, cover_image_url, gallery_image_urls, weekly_hours, timezone,
			booking_settings, published, published_at, status, average_rating, review_count, created_at, updated_at
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25)`
	_, err = r.db.Exec(ctx, query,
		b.ID, b.OwnerID, b.Slug, b.Name, b.Description, b.Category, b.Address, b.Latitude, b.Longitude, b.Phone,
		ptrUUIDValue(b.LogoFileID), documents.colors, documents.branding, b.CoverImageURL, b.GalleryImageURLs,
		documents.hours, b.Timezone, documents.settings, b.Published, b.PublishedAt, b.Status,
		b.AverageRating, b.ReviewCount, b.CreatedAt, b.UpdatedAt,
	)
	return mapBusinessErr(err)
}

func (r *BusinessRepository) Update(ctx context.Context, b *business.Business) error {
	documents, err := encodeBusinessDocuments(b)
	if err != nil {
		return err
	}
	query := `
		UPDATE businesses SET
			slug=$2, name=$3, description=$4, category=$5, address=$6, latitude=$7, longitude=$8, phone=$9,
			logo_file_id=$10, theme_colors=$11, branding=$12, cover_image_url=$13, gallery_image_urls=$14,
			weekly_hours=$15, timezone=$16, booking_settings=$17, published=$18, published_at=$19, status=$20,
			updated_at=now()
		WHERE id=$1 AND deleted_at IS NULL`
	tag, err := r.db.Exec(ctx, query,
		b.ID, b.Slug, b.Name, b.Description, b.Category, b.Address, b.Latitude, b.Longitude, b.Phone,
		ptrUUIDValue(b.LogoFileID), documents.colors, documents.branding, b.CoverImageURL, b.GalleryImageURLs,
		documents.hours, b.Timezone, documents.settings, b.Published, b.PublishedAt, b.Status,
	)
	if err != nil {
		return mapBusinessErr(err)
	}
	return execOne(tag, nil, "business not found")
}

// businessDocuments are the JSONB columns a business row carries.
type businessDocuments struct {
	hours    []byte
	settings []byte
	colors   []byte
	branding []byte
}

func encodeBusinessDocuments(b *business.Business) (businessDocuments, error) {
	var (
		documents businessDocuments
		err       error
	)
	if documents.hours, err = encodeWeeklyHours(b.WeeklyHours); err != nil {
		return documents, apperror.Wrap(apperror.Invalid, "invalid weekly hours", err)
	}
	if documents.settings, err = encodeBookingSettings(b.BookingSettings); err != nil {
		return documents, apperror.Wrap(apperror.Invalid, "invalid booking settings", err)
	}
	if documents.colors, err = encodeThemeColors(b.ThemeColors); err != nil {
		return documents, apperror.Wrap(apperror.Invalid, "invalid theme colors", err)
	}
	if documents.branding, err = encodeBranding(b.Branding); err != nil {
		return documents, apperror.Wrap(apperror.Invalid, "invalid branding", err)
	}
	return documents, nil
}

// mapBusinessErr turns the slug uniqueness violation into the stable code the
// frontend branches on, and leaves every other failure to the shared mapper.
func mapBusinessErr(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && strings.Contains(pgErr.ConstraintName, "slug") {
		return apperror.NewDetailed(apperror.Conflict, "SLUG_TAKEN", "slug is already taken", nil)
	}
	return mapErr(err, "business not found")
}

func (r *BusinessRepository) FindBySlug(ctx context.Context, slug string) (*business.Business, error) {
	return scanBusiness(r.db.QueryRow(ctx, businessSelect()+" WHERE lower(b.slug)=lower($1) AND b.deleted_at IS NULL", slug))
}

func (r *BusinessRepository) SlugExists(ctx context.Context, slug string, excludeID *uuid.UUID) (bool, error) {
	query := "SELECT EXISTS (SELECT 1 FROM businesses WHERE lower(slug)=lower($1) AND deleted_at IS NULL"
	args := []any{slug}
	if excludeID != nil {
		args = append(args, *excludeID)
		query += " AND id <> $2"
	}
	query += ")"
	var exists bool
	if err := r.db.QueryRow(ctx, query, args...).Scan(&exists); err != nil {
		return false, mapErr(err, "business not found")
	}
	return exists, nil
}

func (r *BusinessRepository) SetPublished(ctx context.Context, id uuid.UUID, published bool) error {
	tag, err := r.db.Exec(ctx, `UPDATE businesses
		SET published=$2, published_at=CASE WHEN $2 THEN COALESCE(published_at, now()) ELSE NULL END, updated_at=now()
		WHERE id=$1 AND deleted_at IS NULL`, id, published)
	return execOne(tag, err, "business not found")
}

func (r *BusinessRepository) ListByOwner(ctx context.Context, ownerID uuid.UUID) ([]business.Business, error) {
	rows, err := r.db.Query(ctx, businessSelect()+" WHERE b.owner_id=$1 AND b.deleted_at IS NULL ORDER BY b.created_at DESC", ownerID)
	if err != nil {
		return nil, mapErr(err, "businesses not found")
	}
	defer rows.Close()
	items := []business.Business{}
	for rows.Next() {
		b, err := scanBusiness(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *b)
	}
	return items, mapErr(rows.Err(), "businesses not found")
}

func (r *BusinessRepository) FindByID(ctx context.Context, id uuid.UUID) (*business.Business, error) {
	query := businessSelect() + " WHERE b.id = $1 AND b.deleted_at IS NULL"
	return scanBusiness(r.db.QueryRow(ctx, query, id))
}

func (r *BusinessRepository) Search(ctx context.Context, filter business.SearchFilter) ([]business.Business, int, error) {
	page := filter.Pagination
	if page.PerPage == 0 {
		page = pagination.New(0, 0)
	}
	conditions := []string{"b.deleted_at IS NULL", "b.status = 'ACTIVE'"}
	args := []any{}
	if filter.Category != "" {
		args = append(args, filter.Category)
		conditions = append(conditions, fmt.Sprintf("lower(b.category) = lower($%d)", len(args)))
	}
	if filter.MinRating != nil {
		args = append(args, *filter.MinRating)
		conditions = append(conditions, fmt.Sprintf("b.average_rating >= $%d", len(args)))
	}
	if filter.Service != "" {
		args = append(args, "%"+strings.ToLower(filter.Service)+"%")
		conditions = append(conditions, fmt.Sprintf(`
			EXISTS (
				SELECT 1 FROM services s
				WHERE s.business_id = b.id AND s.deleted_at IS NULL AND s.active = true
				AND lower(s.name) LIKE $%d
			)`, len(args)))
	}
	if filter.OpenNow != nil && *filter.OpenNow {
		// A day can hold several periods, so any period covering the current
		// local time makes the business open, and a date override for today
		// takes precedence over the weekly schedule.
		conditions = append(conditions, `
			(
				CASE WHEN EXISTS (
					SELECT 1 FROM business_date_overrides o
					WHERE o.business_id = b.id AND o.date = (now() AT TIME ZONE b.timezone)::date
				) THEN EXISTS (
					SELECT 1 FROM business_date_overrides o
					CROSS JOIN LATERAL jsonb_to_recordset(o.periods) AS p(open text, close text)
					WHERE o.business_id = b.id
					AND o.date = (now() AT TIME ZONE b.timezone)::date
					AND o.closed = false
					AND o.mode = 'PERIODS'
					AND (now() AT TIME ZONE b.timezone)::time >= p.open::time
					AND (now() AT TIME ZONE b.timezone)::time < p.close::time
				) ELSE EXISTS (
					SELECT 1 FROM jsonb_to_recordset(b.weekly_hours) AS wh(weekday int, closed bool, periods jsonb)
					CROSS JOIN LATERAL jsonb_to_recordset(wh.periods) AS p(open text, close text)
					WHERE wh.weekday = EXTRACT(DOW FROM now() AT TIME ZONE b.timezone)::int
					AND COALESCE(wh.closed, false) = false
					AND (now() AT TIME ZONE b.timezone)::time >= p.open::time
					AND (now() AT TIME ZONE b.timezone)::time < p.close::time
				) END
				AND NOT EXISTS (
					SELECT 1 FROM business_blocked_times bt
					WHERE bt.business_id = b.id AND bt.start_time <= now() AND bt.end_time > now()
				)
			)`)
	}
	if filter.Latitude != nil && filter.Longitude != nil && filter.RadiusKM != nil {
		args = append(args, *filter.Latitude, *filter.Longitude, *filter.RadiusKM)
		latParam := len(args) - 2
		lngParam := len(args) - 1
		radiusParam := len(args)
		conditions = append(conditions, fmt.Sprintf(`
			(6371 * acos(
				least(1, greatest(-1,
					cos(radians($%d)) * cos(radians(b.latitude)) *
					cos(radians(b.longitude) - radians($%d)) +
					sin(radians($%d)) * sin(radians(b.latitude))
				))
			)) <= $%d`, latParam, lngParam, latParam, radiusParam))
	}
	where := "WHERE " + strings.Join(conditions, " AND ")
	var total int
	if err := r.db.QueryRow(ctx, "SELECT count(*) FROM businesses b "+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err, "businesses not found")
	}
	sortClause := "b.created_at DESC"
	switch filter.Sort {
	case "rating":
		sortClause = "b.average_rating DESC, b.review_count DESC"
	case "name":
		sortClause = "b.name ASC"
	case "distance":
		if filter.Latitude != nil && filter.Longitude != nil {
			args = append(args, *filter.Latitude, *filter.Longitude)
			sortClause = fmt.Sprintf(`
				(6371 * acos(
					least(1, greatest(-1,
						cos(radians($%d)) * cos(radians(b.latitude)) *
						cos(radians(b.longitude) - radians($%d)) +
						sin(radians($%d)) * sin(radians(b.latitude))
					))
				)) ASC`, len(args)-1, len(args), len(args)-1)
		}
	}
	args = append(args, page.Limit(), page.Offset())
	query := fmt.Sprintf("%s %s ORDER BY %s LIMIT $%d OFFSET $%d", businessSelect(), where, sortClause, len(args)-1, len(args))
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, mapErr(err, "businesses not found")
	}
	defer rows.Close()
	businesses := []business.Business{}
	for rows.Next() {
		b, err := scanBusiness(rows)
		if err != nil {
			return nil, 0, err
		}
		businesses = append(businesses, *b)
	}
	return businesses, total, mapErr(rows.Err(), "businesses not found")
}

// ListAdmin is the console listing: free-text search, typed filters, an
// explicit sort, and pagination, exactly like every other admin listing.
func (r *BusinessRepository) ListAdmin(ctx context.Context, filter business.AdminFilter) ([]business.Business, int, error) {
	page := filter.Pagination
	if page.PerPage == 0 {
		page = pagination.New(0, 0)
	}
	conditions := []string{"b.deleted_at IS NULL"}
	args := []any{}
	if filter.Status != nil {
		args = append(args, string(*filter.Status))
		conditions = append(conditions, fmt.Sprintf("b.status = $%d", len(args)))
	}
	if filter.Published != nil {
		args = append(args, *filter.Published)
		conditions = append(conditions, fmt.Sprintf("b.published = $%d", len(args)))
	}
	if category := strings.TrimSpace(filter.Category); category != "" {
		args = append(args, category)
		conditions = append(conditions, fmt.Sprintf("lower(b.category) = lower($%d)", len(args)))
	}
	if pattern := searchPattern(filter.Search); pattern != "" {
		args = append(args, pattern)
		conditions = append(conditions, fmt.Sprintf(
			"(b.name ILIKE $%d OR b.slug ILIKE $%d OR b.phone ILIKE $%d)", len(args), len(args), len(args)))
	}
	where := " WHERE " + strings.Join(conditions, " AND ")

	var total int
	countQuery := "SELECT count(*) FROM businesses b" + where
	if err := r.db.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err, "businesses not found")
	}
	order := resolveSort(filter.Sort, map[string]string{
		"created_at": "b.created_at", "name": "lower(b.name)", "slug": "lower(b.slug)",
		"status": "b.status", "rating": "b.average_rating",
	}, "b.created_at DESC")
	args = append(args, page.Limit(), page.Offset())
	query := businessSelect() + where +
		fmt.Sprintf(" ORDER BY %s LIMIT $%d OFFSET $%d", order, len(args)-1, len(args))
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, mapErr(err, "businesses not found")
	}
	defer rows.Close()
	businesses := []business.Business{}
	for rows.Next() {
		b, err := scanBusiness(rows)
		if err != nil {
			return nil, 0, err
		}
		businesses = append(businesses, *b)
	}
	return businesses, total, mapErr(rows.Err(), "businesses not found")
}

func (r *BusinessRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status business.Status) error {
	tag, err := r.db.Exec(ctx, "UPDATE businesses SET status=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL", id, status)
	return execOne(tag, err, "business not found")
}

func (r *BusinessRepository) UpdateRatingSummary(ctx context.Context, id uuid.UUID) error {
	query := `
		UPDATE businesses SET
			average_rating = COALESCE((SELECT ROUND(AVG(rating)::numeric, 2) FROM reviews WHERE business_id=$1 AND status='VISIBLE' AND deleted_at IS NULL), 0),
			review_count = COALESCE((SELECT count(*) FROM reviews WHERE business_id=$1 AND status='VISIBLE' AND deleted_at IS NULL), 0),
			updated_at = now()
		WHERE id=$1 AND deleted_at IS NULL`
	tag, err := r.db.Exec(ctx, query, id)
	return execOne(tag, err, "business not found")
}

// businessColumns is shared by every query that returns a full business so the
// logo and theme colours have an identical shape on all endpoints.
const businessColumns = `
	b.id, b.owner_id, b.slug, b.name, b.description, b.category, b.address, b.latitude, b.longitude,
	b.phone, b.logo_file_id::text, lf.url, lf.mime_type, lf.width, lf.height, b.theme_colors, b.branding,
	b.cover_image_url, b.gallery_image_urls, b.weekly_hours, b.timezone, b.booking_settings,
	b.published, b.published_at, b.status,
	b.average_rating, b.review_count, b.created_at, b.updated_at, b.deleted_at`

const businessFrom = `
	FROM businesses b
	LEFT JOIN uploaded_files lf ON lf.id = b.logo_file_id`

func businessSelect() string {
	return "SELECT " + businessColumns + businessFrom
}

func scanBusiness(row scanner) (*business.Business, error) {
	var b business.Business
	var weeklyHours, bookingSettings, themeColors, branding []byte
	var logoFileID, logoURL, logoMime sql.NullString
	var logoWidth, logoHeight sql.NullInt32
	var publishedAt, deletedAt sql.NullTime
	if err := row.Scan(
		&b.ID, &b.OwnerID, &b.Slug, &b.Name, &b.Description, &b.Category, &b.Address, &b.Latitude, &b.Longitude,
		&b.Phone, &logoFileID, &logoURL, &logoMime, &logoWidth, &logoHeight, &themeColors, &branding,
		&b.CoverImageURL, &b.GalleryImageURLs, &weeklyHours, &b.Timezone, &bookingSettings,
		&b.Published, &publishedAt, &b.Status,
		&b.AverageRating, &b.ReviewCount, &b.CreatedAt, &b.UpdatedAt, &deletedAt,
	); err != nil {
		return nil, mapErr(err, "business not found")
	}
	b.LogoFileID = nullUUIDPtr(logoFileID)
	if b.LogoFileID != nil && logoURL.Valid {
		b.Logo = &business.Logo{
			FileID:   *b.LogoFileID,
			URL:      logoURL.String,
			MimeType: logoMime.String,
			Width:    nullIntPtr(logoWidth),
			Height:   nullIntPtr(logoHeight),
		}
	}
	b.ThemeColors = decodeThemeColors(themeColors)
	b.Branding = decodeBranding(branding)
	b.WeeklyHours = decodeWeeklyHours(weeklyHours)
	b.BookingSettings = decodeBookingSettings(bookingSettings)
	b.SyncLegacyWorkingHours()
	b.PublishedAt = nullTimePtr(publishedAt)
	b.DeletedAt = nullTimePtr(deletedAt)
	if b.GalleryImageURLs == nil {
		b.GalleryImageURLs = []string{}
	}
	return &b, nil
}

type ServiceRepository struct {
	db *pgxpool.Pool
}

func NewServiceRepository(db *pgxpool.Pool) *ServiceRepository {
	return &ServiceRepository{db: db}
}

const serviceColumns = `id, business_id, name, description, duration_minutes, price_rials, active,
	sort_order, created_at, updated_at, deleted_at`

func (r *ServiceRepository) Create(ctx context.Context, svc *service.Service) error {
	query := `
		INSERT INTO services (id, business_id, name, description, duration_minutes, price_rials, active,
			sort_order, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`
	_, err := r.db.Exec(ctx, query, svc.ID, svc.BusinessID, svc.Name, svc.Description, svc.DurationMinutes,
		svc.PriceRials, svc.Active, svc.SortOrder, svc.CreatedAt, svc.UpdatedAt)
	return mapErr(err, "service not found")
}

func (r *ServiceRepository) Update(ctx context.Context, svc *service.Service) error {
	query := `
		UPDATE services
		SET name=$2, description=$3, duration_minutes=$4, price_rials=$5, active=$6, sort_order=$7, updated_at=now()
		WHERE id=$1 AND deleted_at IS NULL`
	tag, err := r.db.Exec(ctx, query, svc.ID, svc.Name, svc.Description, svc.DurationMinutes,
		svc.PriceRials, svc.Active, svc.SortOrder)
	return execOne(tag, err, "service not found")
}

func (r *ServiceRepository) FindByID(ctx context.Context, id uuid.UUID) (*service.Service, error) {
	query := "SELECT " + serviceColumns + " FROM services WHERE id=$1 AND deleted_at IS NULL"
	return scanService(r.db.QueryRow(ctx, query, id))
}

func (r *ServiceRepository) ListByBusiness(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]service.Service, error) {
	query := "SELECT " + serviceColumns + " FROM services WHERE business_id=$1 AND deleted_at IS NULL"
	args := []any{businessID}
	if activeOnly {
		query += " AND active = true"
	}
	// The owner's explicit order wins; the name only breaks ties, so the list
	// is stable even when several services share a position.
	query += " ORDER BY sort_order ASC, name ASC"
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err, "services not found")
	}
	defer rows.Close()
	services := []service.Service{}
	for rows.Next() {
		svc, err := scanService(rows)
		if err != nil {
			return nil, err
		}
		services = append(services, *svc)
	}
	return services, mapErr(rows.Err(), "services not found")
}

func (r *ServiceRepository) SoftDelete(ctx context.Context, id uuid.UUID) error {
	tag, err := r.db.Exec(ctx, "UPDATE services SET active=false, deleted_at=now(), updated_at=now() WHERE id=$1 AND deleted_at IS NULL", id)
	return execOne(tag, err, "service not found")
}

func scanService(row scanner) (*service.Service, error) {
	var svc service.Service
	var deletedAt sql.NullTime
	if err := row.Scan(&svc.ID, &svc.BusinessID, &svc.Name, &svc.Description, &svc.DurationMinutes,
		&svc.PriceRials, &svc.Active, &svc.SortOrder, &svc.CreatedAt, &svc.UpdatedAt, &deletedAt); err != nil {
		return nil, mapErr(err, "service not found")
	}
	svc.DeletedAt = nullTimePtr(deletedAt)
	return &svc, nil
}

type StaffRepository struct {
	db *pgxpool.Pool
}

func NewStaffRepository(db *pgxpool.Pool) *StaffRepository {
	return &StaffRepository{db: db}
}

func (r *StaffRepository) Create(ctx context.Context, member *staff.StaffMember) error {
	hours, err := encodeWeeklyHours(member.WeeklyHours)
	if err != nil {
		return apperror.Wrap(apperror.Invalid, "invalid working hours", err)
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return mapErr(err, "staff member not found")
	}
	defer tx.Rollback(ctx)
	query := `
		INSERT INTO staff_members (id, business_id, user_id, name, bio, active, working_hours, archived_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`
	if _, err := tx.Exec(ctx, query, member.ID, member.BusinessID, ptrUUIDValue(member.UserID), member.Name,
		member.Bio, member.Active, hours, member.ArchivedAt, member.CreatedAt, member.UpdatedAt); err != nil {
		return mapStaffErr(err)
	}
	for _, serviceID := range member.AssignedServiceIDs {
		if _, err := tx.Exec(ctx, "INSERT INTO staff_services (staff_id, service_id) VALUES ($1,$2) ON CONFLICT DO NOTHING", member.ID, serviceID); err != nil {
			return mapErr(err, "staff member not found")
		}
	}
	return mapErr(tx.Commit(ctx), "staff member not found")
}

func (r *StaffRepository) Update(ctx context.Context, member *staff.StaffMember) error {
	hours, err := encodeWeeklyHours(member.WeeklyHours)
	if err != nil {
		return apperror.Wrap(apperror.Invalid, "invalid working hours", err)
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return mapErr(err, "staff member not found")
	}
	defer tx.Rollback(ctx)
	query := `
		UPDATE staff_members
		SET user_id=$2, name=$3, bio=$4, active=$5, working_hours=$6, archived_at=$7, updated_at=now()
		WHERE id=$1 AND deleted_at IS NULL`
	tag, err := tx.Exec(ctx, query, member.ID, ptrUUIDValue(member.UserID), member.Name, member.Bio,
		member.Active, hours, member.ArchivedAt)
	if err != nil {
		return mapStaffErr(err)
	}
	if err := execOne(tag, nil, "staff member not found"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM staff_services WHERE staff_id=$1", member.ID); err != nil {
		return mapErr(err, "staff member not found")
	}
	for _, serviceID := range member.AssignedServiceIDs {
		if _, err := tx.Exec(ctx, "INSERT INTO staff_services (staff_id, service_id) VALUES ($1,$2) ON CONFLICT DO NOTHING", member.ID, serviceID); err != nil {
			return mapErr(err, "staff member not found")
		}
	}
	return mapErr(tx.Commit(ctx), "staff member not found")
}

func (r *StaffRepository) FindByID(ctx context.Context, id uuid.UUID) (*staff.StaffMember, error) {
	query := staffSelect() + " WHERE sm.id=$1 AND sm.deleted_at IS NULL"
	member, err := scanStaff(r.db.QueryRow(ctx, query, id))
	if err != nil {
		return nil, err
	}
	member.AssignedServiceIDs, err = r.staffServices(ctx, member.ID)
	if err != nil {
		return nil, err
	}
	return member, nil
}

func (r *StaffRepository) ListByBusiness(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]staff.StaffMember, error) {
	query := staffSelect() + " WHERE sm.business_id=$1 AND sm.deleted_at IS NULL"
	if activeOnly {
		query += " AND sm.active = true"
	}
	query += " ORDER BY sm.name ASC"
	rows, err := r.db.Query(ctx, query, businessID)
	if err != nil {
		return nil, mapErr(err, "staff members not found")
	}
	defer rows.Close()
	members := []staff.StaffMember{}
	for rows.Next() {
		member, err := scanStaff(rows)
		if err != nil {
			return nil, err
		}
		member.AssignedServiceIDs, err = r.staffServices(ctx, member.ID)
		if err != nil {
			return nil, err
		}
		members = append(members, *member)
	}
	return members, mapErr(rows.Err(), "staff members not found")
}

// CountActiveBookings reports how many appointments an archived member would
// still be holding, so the dashboard can say so rather than silently orphaning
// them.
func (r *StaffRepository) CountActiveBookings(ctx context.Context, staffID uuid.UUID, from time.Time) (int, error) {
	var count int
	err := r.db.QueryRow(ctx, `
		SELECT count(*) FROM bookings
		WHERE staff_id=$1 AND deleted_at IS NULL
		AND status IN ('PENDING', 'CONFIRMED') AND start_time >= $2`, staffID, from.UTC()).Scan(&count)
	return count, mapErr(err, "staff member not found")
}

// mapStaffErr reports the duplicate active name with a stable code: that is
// what an accidentally repeated default staff member looks like.
func mapStaffErr(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && strings.Contains(pgErr.ConstraintName, "active_name") {
		return apperror.NewDetailed(apperror.Conflict, "STAFF_NAME_TAKEN",
			"an active staff member with this name already exists", nil)
	}
	return mapErr(err, "staff member not found")
}

func (r *StaffRepository) staffServices(ctx context.Context, staffID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := r.db.Query(ctx, "SELECT service_id FROM staff_services WHERE staff_id=$1 ORDER BY service_id", staffID)
	if err != nil {
		return nil, mapErr(err, "staff services not found")
	}
	defer rows.Close()
	ids := []uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr(err, "staff services not found")
		}
		ids = append(ids, id)
	}
	return ids, mapErr(rows.Err(), "staff services not found")
}

func staffSelect() string {
	return `
		SELECT sm.id, sm.business_id, sm.user_id::text, sm.name, sm.bio, sm.active, sm.working_hours,
			sm.archived_at, sm.created_at, sm.updated_at, sm.deleted_at
		FROM staff_members sm`
}

func scanStaff(row scanner) (*staff.StaffMember, error) {
	var member staff.StaffMember
	var userID sql.NullString
	var workingHours []byte
	var archivedAt, deletedAt sql.NullTime
	if err := row.Scan(&member.ID, &member.BusinessID, &userID, &member.Name, &member.Bio, &member.Active,
		&workingHours, &archivedAt, &member.CreatedAt, &member.UpdatedAt, &deletedAt); err != nil {
		return nil, mapErr(err, "staff member not found")
	}
	member.UserID = nullUUIDPtr(userID)
	member.WeeklyHours = decodeWeeklyHours(workingHours)
	member.ArchivedAt = nullTimePtr(archivedAt)
	member.DeletedAt = nullTimePtr(deletedAt)
	return &member, nil
}

type BookingRepository struct {
	db *pgxpool.Pool
}

func NewBookingRepository(db *pgxpool.Pool) *BookingRepository {
	return &BookingRepository{db: db}
}

// Create stores a booking under serializable isolation, behind a transaction
// advisory lock taken on the business.
//
// The lock is what makes the check below decisive: the exclusion constraints
// added in the migrations compare bare time ranges, so on their own they can
// neither see the appointment gap nor notice that an unassigned booking
// occupies the whole business. Serializing the writes of one business lets the
// in-transaction query answer both questions, and the constraints plus the
// conflict trigger stay as a backstop.
func (r *BookingRepository) Create(ctx context.Context, bk *booking.Booking, guard booking.Guard) error {
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return mapErr(err, "booking not found")
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))", bk.BusinessID.String()); err != nil {
		return mapBookingErr(err)
	}
	conflict, err := hasSlotConflictTx(ctx, tx, bk.BusinessID, bk.StaffID, bk.StartTime, bk.EndTime, guard.GapMinutes, nil)
	if err != nil {
		return err
	}
	if conflict {
		return errSlotUnavailable()
	}

	query := `
		INSERT INTO bookings (id, customer_id, customer_name, customer_phone, business_id, service_id, staff_id,
			start_time, end_time, status, source, notes, tracking_token, idempotency_key, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`
	if _, err := tx.Exec(ctx, query, bk.ID, ptrUUIDValue(bk.CustomerID), bk.CustomerName, bk.CustomerPhone,
		bk.BusinessID, bk.ServiceID, ptrUUIDValue(bk.StaffID), bk.StartTime, bk.EndTime, bk.Status, bk.Source, bk.Notes,
		nullableText(bk.TrackingToken), nullableText(bk.IdempotencyKey), bk.CreatedAt, bk.UpdatedAt); err != nil {
		return mapBookingErr(err)
	}
	return mapBookingErr(tx.Commit(ctx))
}

func errSlotUnavailable() error {
	return apperror.NewDetailed(apperror.Conflict, "SLOT_UNAVAILABLE", "this time slot is no longer available", nil)
}

// mapBookingErr reports the overlap and idempotency violations with the stable
// codes the frontend branches on.
func mapBookingErr(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23P01":
			return errSlotUnavailable()
		case pgErr.Code == "23505" && strings.Contains(pgErr.ConstraintName, "idempotency"):
			return apperror.NewDetailed(apperror.Conflict, "IDEMPOTENCY_KEY_IN_USE",
				"a different booking is already using this idempotency key", nil)
		// A serialization failure means a concurrent request won the same slot.
		case pgErr.Code == "40001":
			return errSlotUnavailable()
		}
	}
	return mapErr(err, "booking not found")
}

func (r *BookingRepository) FindByIdempotencyKey(ctx context.Context, businessID uuid.UUID, key string) (*booking.Booking, error) {
	query := bookingSelect() + " WHERE bk.business_id=$1 AND bk.idempotency_key=$2 AND bk.deleted_at IS NULL"
	return scanBooking(r.db.QueryRow(ctx, query, businessID, key))
}

func (r *BookingRepository) ListActiveBetween(ctx context.Context, businessID uuid.UUID, from, to time.Time) ([]booking.Booking, error) {
	query := bookingSelect() + `
		WHERE bk.business_id=$1 AND bk.deleted_at IS NULL
		AND bk.status IN ('PENDING', 'CONFIRMED')
		AND bk.start_time < $3 AND bk.end_time > $2
		ORDER BY bk.start_time`
	rows, err := r.db.Query(ctx, query, businessID, from, to)
	if err != nil {
		return nil, mapErr(err, "bookings not found")
	}
	defer rows.Close()
	bookings := []booking.Booking{}
	for rows.Next() {
		bk, err := scanBooking(rows)
		if err != nil {
			return nil, err
		}
		bookings = append(bookings, *bk)
	}
	return bookings, mapErr(rows.Err(), "bookings not found")
}

func (r *BookingRepository) FindByID(ctx context.Context, id uuid.UUID) (*booking.Booking, error) {
	query := bookingSelect() + " WHERE bk.id=$1 AND bk.deleted_at IS NULL"
	return scanBooking(r.db.QueryRow(ctx, query, id))
}

func (r *BookingRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status booking.Status) error {
	tag, err := r.db.Exec(ctx, "UPDATE bookings SET status=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL", id, status)
	return execOne(tag, err, "booking not found")
}

type queryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// hasSlotConflictTx reports whether an active booking already stands in the
// way. The gap widens the compared window on both sides, so it is the minimum
// distance between the end of one appointment and the start of the next.
//
// A booking with no staff member occupies the business as a whole: it blocks
// every member, and every member's booking blocks it in turn. A booking that
// does name a member only competes with that member and with the unassigned
// ones.
func hasSlotConflictTx(ctx context.Context, q queryer, businessID uuid.UUID, staffID *uuid.UUID,
	start, end time.Time, gapMinutes int, excludeBookingID *uuid.UUID) (bool, error) {
	args := []any{businessID, start, end, gapMinutes, ptrUUIDValue(staffID)}
	query := `
		SELECT EXISTS (
			SELECT 1 FROM bookings
			WHERE business_id = $1
			AND deleted_at IS NULL
			AND status IN ('PENDING', 'CONFIRMED')
			AND start_time < ($3::timestamptz + make_interval(mins => $4::int))
			AND end_time   > ($2::timestamptz - make_interval(mins => $4::int))
			AND ($5::uuid IS NULL OR staff_id IS NULL OR staff_id = $5::uuid)`
	if excludeBookingID != nil {
		args = append(args, *excludeBookingID)
		query += fmt.Sprintf(" AND id <> $%d", len(args))
	}
	query += ")"
	var exists bool
	if err := q.QueryRow(ctx, query, args...).Scan(&exists); err != nil {
		return false, mapErr(err, "booking conflict not found")
	}
	return exists, nil
}

func (r *BookingRepository) List(ctx context.Context, filter booking.ListFilter) ([]booking.Booking, int, error) {
	page := filter.Pagination
	if page.PerPage == 0 {
		page = pagination.New(0, 0)
	}
	conditions := []string{"bk.deleted_at IS NULL"}
	args := []any{}
	if filter.CustomerID != nil {
		args = append(args, *filter.CustomerID)
		conditions = append(conditions, fmt.Sprintf("bk.customer_id=$%d", len(args)))
	}
	if filter.BusinessID != nil {
		args = append(args, *filter.BusinessID)
		conditions = append(conditions, fmt.Sprintf("bk.business_id=$%d", len(args)))
	}
	if filter.StaffID != nil {
		args = append(args, *filter.StaffID)
		conditions = append(conditions, fmt.Sprintf("bk.staff_id=$%d", len(args)))
	}
	if filter.Status != nil {
		args = append(args, *filter.Status)
		conditions = append(conditions, fmt.Sprintf("bk.status=$%d", len(args)))
	}
	if filter.From != nil {
		args = append(args, *filter.From)
		conditions = append(conditions, fmt.Sprintf("bk.start_time >= $%d", len(args)))
	}
	if filter.To != nil {
		args = append(args, *filter.To)
		conditions = append(conditions, fmt.Sprintf("bk.start_time < $%d", len(args)))
	}
	if filter.Source != nil {
		args = append(args, string(*filter.Source))
		conditions = append(conditions, fmt.Sprintf("bk.source=$%d", len(args)))
	}
	if pattern := searchPattern(filter.Search); pattern != "" {
		args = append(args, pattern)
		conditions = append(conditions, fmt.Sprintf(
			"(bk.customer_name ILIKE $%d OR bk.customer_phone ILIKE $%d)", len(args), len(args)))
	}
	where := "WHERE " + strings.Join(conditions, " AND ")
	var total int
	if err := r.db.QueryRow(ctx, "SELECT count(*) FROM bookings bk "+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err, "bookings not found")
	}
	order := resolveSort(filter.Sort, map[string]string{
		"start_time": "bk.start_time", "created_at": "bk.created_at",
		"status": "bk.status", "customer_name": "lower(bk.customer_name)",
	}, "bk.start_time DESC")
	args = append(args, page.Limit(), page.Offset())
	query := fmt.Sprintf("%s %s ORDER BY %s LIMIT $%d OFFSET $%d", bookingSelect(), where, order, len(args)-1, len(args))
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, mapErr(err, "bookings not found")
	}
	defer rows.Close()
	bookings := []booking.Booking{}
	for rows.Next() {
		bk, err := scanBooking(rows)
		if err != nil {
			return nil, 0, err
		}
		bookings = append(bookings, *bk)
	}
	return bookings, total, mapErr(rows.Err(), "bookings not found")
}

func bookingSelect() string {
	return `
		SELECT bk.id, bk.customer_id::text, bk.customer_name, bk.customer_phone, bk.business_id, bk.service_id,
			bk.staff_id::text, bk.start_time, bk.end_time, bk.status, bk.source, bk.notes, bk.tracking_token,
			bk.idempotency_key, bk.created_at, bk.updated_at, bk.deleted_at,
			s.id, s.name, sm.id::text, sm.name
		FROM bookings bk
		JOIN services s ON s.id=bk.service_id
		LEFT JOIN staff_members sm ON sm.id=bk.staff_id`
}

func scanBooking(row scanner) (*booking.Booking, error) {
	var bk booking.Booking
	var customerID, staffID, trackingToken, idempotencyKey, staffRefID, staffName sql.NullString
	var deletedAt sql.NullTime
	var serviceID uuid.UUID
	var serviceName string
	if err := row.Scan(&bk.ID, &customerID, &bk.CustomerName, &bk.CustomerPhone, &bk.BusinessID, &bk.ServiceID,
		&staffID, &bk.StartTime, &bk.EndTime, &bk.Status, &bk.Source, &bk.Notes, &trackingToken, &idempotencyKey,
		&bk.CreatedAt, &bk.UpdatedAt, &deletedAt, &serviceID, &serviceName, &staffRefID, &staffName); err != nil {
		return nil, mapErr(err, "booking not found")
	}
	bk.StaffID = nullUUIDPtr(staffID)
	bk.CustomerID = nullUUIDPtr(customerID)
	bk.TrackingToken = trackingToken.String
	bk.IdempotencyKey = idempotencyKey.String
	bk.Service = &booking.Reference{ID: serviceID, Name: serviceName}
	if id := nullUUIDPtr(staffRefID); id != nil {
		bk.Staff = &booking.Reference{ID: *id, Name: staffName.String}
	}
	bk.DeletedAt = nullTimePtr(deletedAt)
	return &bk, nil
}

type ReviewRepository struct {
	db *pgxpool.Pool
}

func NewReviewRepository(db *pgxpool.Pool) *ReviewRepository {
	return &ReviewRepository{db: db}
}

func (r *ReviewRepository) Create(ctx context.Context, rv *review.Review) error {
	query := `
		INSERT INTO reviews (id, booking_id, business_id, customer_id, rating, comment, image_urls, status, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`
	_, err := r.db.Exec(ctx, query, rv.ID, rv.BookingID, rv.BusinessID, rv.CustomerID, rv.Rating, rv.Comment, rv.ImageURLs, rv.Status, rv.CreatedAt, rv.UpdatedAt)
	return mapErr(err, "review not found")
}

func (r *ReviewRepository) FindByBookingID(ctx context.Context, bookingID uuid.UUID) (*review.Review, error) {
	query := reviewSelect() + " WHERE booking_id=$1 AND deleted_at IS NULL"
	return scanReview(r.db.QueryRow(ctx, query, bookingID))
}

func (r *ReviewRepository) List(ctx context.Context, filter review.ListFilter) ([]review.Review, int, error) {
	page := filter.Pagination
	if page.PerPage == 0 {
		page = pagination.New(0, 0)
	}
	conditions := []string{"deleted_at IS NULL"}
	args := []any{}
	if filter.BusinessID != nil {
		args = append(args, *filter.BusinessID)
		conditions = append(conditions, fmt.Sprintf("business_id=$%d", len(args)))
	}
	if filter.Status != nil {
		args = append(args, *filter.Status)
		conditions = append(conditions, fmt.Sprintf("status=$%d", len(args)))
	}
	if filter.MinRating != nil {
		args = append(args, *filter.MinRating)
		conditions = append(conditions, fmt.Sprintf("rating >= $%d", len(args)))
	}
	if pattern := searchPattern(filter.Search); pattern != "" {
		args = append(args, pattern)
		conditions = append(conditions, fmt.Sprintf("comment ILIKE $%d", len(args)))
	}
	where := "WHERE " + strings.Join(conditions, " AND ")
	var total int
	if err := r.db.QueryRow(ctx, "SELECT count(*) FROM reviews "+where, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err, "reviews not found")
	}
	order := resolveSort(filter.Sort, map[string]string{
		"created_at": "created_at", "rating": "rating", "status": "status",
	}, "created_at DESC")
	args = append(args, page.Limit(), page.Offset())
	query := fmt.Sprintf("%s %s ORDER BY %s LIMIT $%d OFFSET $%d", reviewSelect(), where, order, len(args)-1, len(args))
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, mapErr(err, "reviews not found")
	}
	defer rows.Close()
	reviews := []review.Review{}
	for rows.Next() {
		rv, err := scanReview(rows)
		if err != nil {
			return nil, 0, err
		}
		reviews = append(reviews, *rv)
	}
	return reviews, total, mapErr(rows.Err(), "reviews not found")
}

func (r *ReviewRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status review.Status) error {
	tag, err := r.db.Exec(ctx, "UPDATE reviews SET status=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL", id, status)
	return execOne(tag, err, "review not found")
}

func reviewSelect() string {
	return `
		SELECT id, booking_id, business_id, customer_id, rating, comment, image_urls, status, created_at, updated_at, deleted_at
		FROM reviews`
}

func scanReview(row scanner) (*review.Review, error) {
	var rv review.Review
	var deletedAt sql.NullTime
	if err := row.Scan(&rv.ID, &rv.BookingID, &rv.BusinessID, &rv.CustomerID, &rv.Rating, &rv.Comment, &rv.ImageURLs, &rv.Status, &rv.CreatedAt, &rv.UpdatedAt, &deletedAt); err != nil {
		return nil, mapErr(err, "review not found")
	}
	rv.DeletedAt = nullTimePtr(deletedAt)
	if rv.ImageURLs == nil {
		rv.ImageURLs = []string{}
	}
	return &rv, nil
}

type FavoriteRepository struct {
	db *pgxpool.Pool
}

func NewFavoriteRepository(db *pgxpool.Pool) *FavoriteRepository {
	return &FavoriteRepository{db: db}
}

func (r *FavoriteRepository) Add(ctx context.Context, userID, businessID uuid.UUID) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO favorites (user_id, business_id, created_at)
		VALUES ($1,$2,now())
		ON CONFLICT (user_id, business_id) DO NOTHING`, userID, businessID)
	return mapErr(err, "favorite not found")
}

func (r *FavoriteRepository) Remove(ctx context.Context, userID, businessID uuid.UUID) error {
	tag, err := r.db.Exec(ctx, "DELETE FROM favorites WHERE user_id=$1 AND business_id=$2", userID, businessID)
	return execOne(tag, err, "favorite not found")
}

func (r *FavoriteRepository) ListByUser(ctx context.Context, userID uuid.UUID, page pagination.Page) ([]favorite.Favorite, int, error) {
	if page.PerPage == 0 {
		page = pagination.New(0, 0)
	}
	var total int
	if err := r.db.QueryRow(ctx, "SELECT count(*) FROM favorites WHERE user_id=$1", userID).Scan(&total); err != nil {
		return nil, 0, mapErr(err, "favorites not found")
	}
	query := `
		SELECT f.user_id, f.business_id, f.created_at, ` + businessColumns + `
		FROM favorites f
		JOIN businesses b ON b.id = f.business_id AND b.deleted_at IS NULL
		LEFT JOIN uploaded_files lf ON lf.id = b.logo_file_id
		WHERE f.user_id=$1
		ORDER BY f.created_at DESC LIMIT $2 OFFSET $3`
	rows, err := r.db.Query(ctx, query, userID, page.Limit(), page.Offset())
	if err != nil {
		return nil, 0, mapErr(err, "favorites not found")
	}
	defer rows.Close()
	favorites := []favorite.Favorite{}
	for rows.Next() {
		var fav favorite.Favorite
		b, err := scanBusiness(prefixedScanner{rows: rows, prefix: []any{&fav.UserID, &fav.BusinessID, &fav.CreatedAt}})
		if err != nil {
			return nil, 0, err
		}
		fav.Business = b
		favorites = append(favorites, fav)
	}
	return favorites, total, mapErr(rows.Err(), "favorites not found")
}

type ReferralRepository struct {
	db *pgxpool.Pool
}

func NewReferralRepository(db *pgxpool.Pool) *ReferralRepository {
	return &ReferralRepository{db: db}
}

func (r *ReferralRepository) Create(ctx context.Context, ref *referral.Referral) error {
	query := `
		INSERT INTO referrals (id, sender_user_id, business_id, receiver_name, receiver_contact, message, referral_code, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`
	_, err := r.db.Exec(ctx, query, ref.ID, ref.SenderUserID, ref.BusinessID, ref.ReceiverName, ref.ReceiverContact, ref.Message, ref.ReferralCode, ref.CreatedAt)
	return mapErr(err, "referral not found")
}

func (r *ReferralRepository) CodeExists(ctx context.Context, code string) (bool, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM referrals WHERE referral_code=$1)", code).Scan(&exists); err != nil {
		return false, mapErr(err, "referral not found")
	}
	return exists, nil
}

func (r *ReferralRepository) List(ctx context.Context, page pagination.Page) ([]referral.Referral, int, error) {
	if page.PerPage == 0 {
		page = pagination.New(0, 0)
	}
	var total int
	if err := r.db.QueryRow(ctx, "SELECT count(*) FROM referrals").Scan(&total); err != nil {
		return nil, 0, mapErr(err, "referrals not found")
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, sender_user_id, business_id, receiver_name, receiver_contact, message, referral_code, created_at
		FROM referrals ORDER BY created_at DESC LIMIT $1 OFFSET $2`, page.Limit(), page.Offset())
	if err != nil {
		return nil, 0, mapErr(err, "referrals not found")
	}
	defer rows.Close()
	refs := []referral.Referral{}
	for rows.Next() {
		var ref referral.Referral
		if err := rows.Scan(&ref.ID, &ref.SenderUserID, &ref.BusinessID, &ref.ReceiverName, &ref.ReceiverContact, &ref.Message, &ref.ReferralCode, &ref.CreatedAt); err != nil {
			return nil, 0, mapErr(err, "referrals not found")
		}
		refs = append(refs, ref)
	}
	return refs, total, mapErr(rows.Err(), "referrals not found")
}

type OTPRepository struct{ db *pgxpool.Pool }

func NewOTPRepository(db *pgxpool.Pool) *OTPRepository { return &OTPRepository{db: db} }

func (r *OTPRepository) Create(ctx context.Context, item *otp.Challenge) error {
	_, err := r.db.Exec(ctx, `INSERT INTO otp_challenges
		(id, phone, purpose, code_hash, expires_at, attempts, verified_at, request_ip, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, item.ID, item.Phone, item.Purpose, item.CodeHash,
		item.ExpiresAt, item.Attempts, item.VerifiedAt, item.RequestIP, item.CreatedAt)
	return mapErr(err, "OTP challenge not found")
}

func (r *OTPRepository) FindLatest(ctx context.Context, phone string, purpose otp.Purpose) (*otp.Challenge, error) {
	var item otp.Challenge
	var verifiedAt sql.NullTime
	err := r.db.QueryRow(ctx, `SELECT id, phone, purpose, code_hash, expires_at, attempts, verified_at, request_ip, created_at
		FROM otp_challenges WHERE phone=$1 AND purpose=$2 AND verified_at IS NULL ORDER BY created_at DESC LIMIT 1`, phone, purpose).
		Scan(&item.ID, &item.Phone, &item.Purpose, &item.CodeHash, &item.ExpiresAt, &item.Attempts, &verifiedAt, &item.RequestIP, &item.CreatedAt)
	if err != nil {
		return nil, mapErr(err, "OTP challenge not found")
	}
	item.VerifiedAt = nullTimePtr(verifiedAt)
	return &item, nil
}

func (r *OTPRepository) CountRecentByPhone(ctx context.Context, phone string, since time.Time) (int, error) {
	var count int
	err := r.db.QueryRow(ctx, "SELECT count(*) FROM otp_challenges WHERE phone=$1 AND created_at >= $2", phone, since).Scan(&count)
	return count, mapErr(err, "OTP challenges not found")
}

func (r *OTPRepository) CountRecentByIP(ctx context.Context, ip string, since time.Time) (int, error) {
	if strings.TrimSpace(ip) == "" {
		return 0, nil
	}
	var count int
	err := r.db.QueryRow(ctx, "SELECT count(*) FROM otp_challenges WHERE request_ip=$1 AND created_at >= $2", ip, since).Scan(&count)
	return count, mapErr(err, "OTP challenges not found")
}

func (r *OTPRepository) IncrementAttempts(ctx context.Context, id uuid.UUID) error {
	tag, err := r.db.Exec(ctx, "UPDATE otp_challenges SET attempts=attempts+1 WHERE id=$1", id)
	return execOne(tag, err, "OTP challenge not found")
}

// MarkVerified consumes the challenge. The conditional update is what makes a
// code single use even when two requests arrive at the same time.
func (r *OTPRepository) MarkVerified(ctx context.Context, id uuid.UUID, at time.Time) (bool, error) {
	tag, err := r.db.Exec(ctx, "UPDATE otp_challenges SET verified_at=$2 WHERE id=$1 AND verified_at IS NULL", id, at)
	if err != nil {
		return false, mapErr(err, "OTP challenge not found")
	}
	return tag.RowsAffected() > 0, nil
}

type NotificationRepository struct{ db *pgxpool.Pool }

func NewNotificationRepository(db *pgxpool.Pool) *NotificationRepository {
	return &NotificationRepository{db: db}
}

func (r *NotificationRepository) Create(ctx context.Context, item *notification.Notification) error {
	data, err := json.Marshal(item.Data)
	if err != nil {
		return apperror.Wrap(apperror.Invalid, "invalid notification data", err)
	}
	_, err = r.db.Exec(ctx, `INSERT INTO notifications (id,user_id,type,title,message,data,read_at,created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, item.ID, item.UserID, item.Type, item.Title, item.Message, data, item.ReadAt, item.CreatedAt)
	return mapErr(err, "notification not found")
}

func (r *NotificationRepository) ListByUser(ctx context.Context, userID uuid.UUID) ([]notification.Notification, error) {
	rows, err := r.db.Query(ctx, `SELECT id,user_id,type,title,message,data,read_at,created_at
		FROM notifications WHERE user_id=$1 ORDER BY created_at DESC LIMIT 100`, userID)
	if err != nil {
		return nil, mapErr(err, "notifications not found")
	}
	defer rows.Close()
	items := []notification.Notification{}
	for rows.Next() {
		var item notification.Notification
		var data []byte
		var readAt sql.NullTime
		if err := rows.Scan(&item.ID, &item.UserID, &item.Type, &item.Title, &item.Message, &data, &readAt, &item.CreatedAt); err != nil {
			return nil, mapErr(err, "notifications not found")
		}
		item.ReadAt = nullTimePtr(readAt)
		if err := json.Unmarshal(data, &item.Data); err != nil {
			item.Data = map[string]any{}
		}
		items = append(items, item)
	}
	return items, mapErr(rows.Err(), "notifications not found")
}

func (r *NotificationRepository) MarkRead(ctx context.Context, id, userID uuid.UUID) error {
	tag, err := r.db.Exec(ctx, `UPDATE notifications SET read_at=COALESCE(read_at,now()) WHERE id=$1 AND user_id=$2`, id, userID)
	return execOne(tag, err, "notification not found")
}
