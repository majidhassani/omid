package application

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/file"
	"github.com/majid/omid-booking/internal/domain/otp"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/session"
	"github.com/majid/omid-booking/internal/domain/sms"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type fakeBusinessRepo struct {
	mu             sync.Mutex
	items          map[uuid.UUID]*business.Business
	availabilities map[uuid.UUID]*common.Availability
	ratingUpdated  bool
	published      map[uuid.UUID]bool
}

func newFakeBusinessRepo(items ...*business.Business) *fakeBusinessRepo {
	repo := &fakeBusinessRepo{
		items:          map[uuid.UUID]*business.Business{},
		availabilities: map[uuid.UUID]*common.Availability{},
		published:      map[uuid.UUID]bool{},
	}
	for _, item := range items {
		repo.items[item.ID] = item
	}
	return repo
}

func (r *fakeBusinessRepo) Create(ctx context.Context, b *business.Business) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.items {
		if existing.Slug != "" && existing.Slug == b.Slug {
			return apperror.NewDetailed(apperror.Conflict, "SLUG_TAKEN", "slug is already taken", nil)
		}
	}
	r.items[b.ID] = b
	return nil
}

func (r *fakeBusinessRepo) Update(ctx context.Context, b *business.Business) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[b.ID] = b
	return nil
}

func (r *fakeBusinessRepo) FindByID(ctx context.Context, id uuid.UUID) (*business.Business, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "business not found")
	}
	copied := *b
	return &copied, nil
}

func (r *fakeBusinessRepo) FindBySlug(ctx context.Context, slug string) (*business.Business, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, item := range r.items {
		if item.Slug == slug {
			copied := *item
			return &copied, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "business not found")
}

func (r *fakeBusinessRepo) ListByOwner(ctx context.Context, ownerID uuid.UUID) ([]business.Business, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []business.Business{}
	for _, item := range r.items {
		if item.OwnerID == ownerID {
			items = append(items, *item)
		}
	}
	return items, nil
}

func (r *fakeBusinessRepo) Search(ctx context.Context, filter business.SearchFilter) ([]business.Business, int, error) {
	return nil, 0, nil
}

func (r *fakeBusinessRepo) ListAdmin(ctx context.Context, page pagination.Page) ([]business.Business, int, error) {
	return nil, 0, nil
}

func (r *fakeBusinessRepo) UpdateStatus(ctx context.Context, id uuid.UUID, status business.Status) error {
	return nil
}

func (r *fakeBusinessRepo) UpdateRatingSummary(ctx context.Context, id uuid.UUID) error {
	r.ratingUpdated = true
	return nil
}

func (r *fakeBusinessRepo) SlugExists(ctx context.Context, slug string, excludeID *uuid.UUID) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, item := range r.items {
		if item.Slug != slug {
			continue
		}
		if excludeID != nil && item.ID == *excludeID {
			continue
		}
		return true, nil
	}
	return false, nil
}

func (r *fakeBusinessRepo) SetPublished(ctx context.Context, id uuid.UUID, published bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.items[id]
	if !ok {
		return apperror.New(apperror.NotFound, "business not found")
	}
	b.Published = published
	r.published[id] = published
	return nil
}

func (r *fakeBusinessRepo) LoadAvailability(ctx context.Context, id uuid.UUID, from, to *time.Time) (*common.Availability, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "business not found")
	}
	stored, exists := r.availabilities[id]
	if !exists {
		return &common.Availability{
			Timezone:        b.Timezone,
			WeeklyHours:     b.WeeklyHours,
			DateOverrides:   []common.DateOverride{},
			BlockedTimes:    []common.BlockedTime{},
			BookingSettings: b.BookingSettings,
		}, nil
	}
	copied := *stored
	if from != nil || to != nil {
		filtered := []common.DateOverride{}
		for _, override := range stored.DateOverrides {
			if from != nil && override.Date < from.Format(common.DateLayout) {
				continue
			}
			if to != nil && override.Date > to.Format(common.DateLayout) {
				continue
			}
			filtered = append(filtered, override)
		}
		copied.DateOverrides = filtered
	}
	return &copied, nil
}

func (r *fakeBusinessRepo) ReplaceAvailability(ctx context.Context, id uuid.UUID, availability common.Availability) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.items[id]
	if !ok {
		return apperror.New(apperror.NotFound, "business not found")
	}
	copied := availability
	r.availabilities[id] = &copied
	b.Timezone = availability.Timezone
	b.WeeklyHours = availability.WeeklyHours
	b.BookingSettings = availability.BookingSettings
	return nil
}

func (r *fakeBusinessRepo) UpsertDateOverride(ctx context.Context, id uuid.UUID, override common.DateOverride) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.items[id]
	if !ok {
		return apperror.New(apperror.NotFound, "business not found")
	}
	stored, exists := r.availabilities[id]
	if !exists {
		stored = &common.Availability{
			Timezone:        b.Timezone,
			WeeklyHours:     b.WeeklyHours,
			BookingSettings: b.BookingSettings,
		}
		r.availabilities[id] = stored
	}
	replaced := false
	for index := range stored.DateOverrides {
		if stored.DateOverrides[index].Date == override.Date {
			stored.DateOverrides[index] = override
			replaced = true
			break
		}
	}
	if !replaced {
		stored.DateOverrides = append(stored.DateOverrides, override)
	}
	sort.SliceStable(stored.DateOverrides, func(i, j int) bool {
		return stored.DateOverrides[i].Date < stored.DateOverrides[j].Date
	})
	return nil
}

func (r *fakeBusinessRepo) DeleteDateOverride(ctx context.Context, id uuid.UUID, date string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	stored, exists := r.availabilities[id]
	if !exists {
		return false, nil
	}
	kept := []common.DateOverride{}
	removed := false
	for _, override := range stored.DateOverrides {
		if override.Date == date {
			removed = true
			continue
		}
		kept = append(kept, override)
	}
	stored.DateOverrides = kept
	return removed, nil
}

type fakeServiceRepo struct {
	items map[uuid.UUID]*service.Service
}

func (r *fakeServiceRepo) Create(ctx context.Context, svc *service.Service) error { return nil }
func (r *fakeServiceRepo) Update(ctx context.Context, svc *service.Service) error { return nil }
func (r *fakeServiceRepo) FindByID(ctx context.Context, id uuid.UUID) (*service.Service, error) {
	svc, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "service not found")
	}
	return svc, nil
}

func (r *fakeServiceRepo) ListByBusiness(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]service.Service, error) {
	items := []service.Service{}
	for _, item := range r.items {
		if item.BusinessID == businessID && (!activeOnly || item.Active) {
			items = append(items, *item)
		}
	}
	return items, nil
}
func (r *fakeServiceRepo) SoftDelete(ctx context.Context, id uuid.UUID) error { return nil }

type fakeStaffRepo struct {
	items map[uuid.UUID]*staff.StaffMember
}

func (r *fakeStaffRepo) Create(ctx context.Context, member *staff.StaffMember) error { return nil }
func (r *fakeStaffRepo) Update(ctx context.Context, member *staff.StaffMember) error { return nil }
func (r *fakeStaffRepo) FindByID(ctx context.Context, id uuid.UUID) (*staff.StaffMember, error) {
	member, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "staff not found")
	}
	return member, nil
}

func (r *fakeStaffRepo) ListByBusiness(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]staff.StaffMember, error) {
	items := []staff.StaffMember{}
	for _, item := range r.items {
		if item.BusinessID == businessID && (!activeOnly || item.Active) {
			items = append(items, *item)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].ID.String() < items[j].ID.String() })
	return items, nil
}

type fakeBookingRepo struct {
	mu       sync.Mutex
	conflict bool
	created  *booking.Booking
	items    map[uuid.UUID]*booking.Booking
	active   []booking.Booking
	// createErr simulates the database rejecting a booking, which is how a
	// lost race surfaces.
	createErr error
}

func (r *fakeBookingRepo) Create(ctx context.Context, bk *booking.Booking) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.createErr != nil {
		return r.createErr
	}
	// The unique index on (business_id, idempotency_key) is what really stops a
	// duplicate; the fake mirrors that.
	if bk.IdempotencyKey != "" {
		for _, existing := range r.items {
			if existing.BusinessID == bk.BusinessID && existing.IdempotencyKey == bk.IdempotencyKey {
				return apperror.NewDetailed(apperror.Conflict, "IDEMPOTENCY_KEY_IN_USE", "duplicate idempotency key", nil)
			}
		}
	}
	// The exclusion constraint rejects an overlapping booking even when two
	// requests pass their pre-checks at the same time.
	for _, existing := range r.active {
		if existing.Status != booking.StatusPending && existing.Status != booking.StatusConfirmed {
			continue
		}
		sameTarget := (bk.StaffID != nil && existing.StaffID != nil && *bk.StaffID == *existing.StaffID) ||
			(bk.StaffID == nil && existing.StaffID == nil && bk.BusinessID == existing.BusinessID)
		if sameTarget && existing.StartTime.Before(bk.EndTime) && existing.EndTime.After(bk.StartTime) {
			return apperror.NewDetailed(apperror.Conflict, "SLOT_UNAVAILABLE", "this time slot is no longer available", nil)
		}
	}
	if r.items == nil {
		r.items = map[uuid.UUID]*booking.Booking{}
	}
	r.items[bk.ID] = bk
	r.active = append(r.active, *bk)
	r.created = bk
	return nil
}

func (r *fakeBookingRepo) FindByID(ctx context.Context, id uuid.UUID) (*booking.Booking, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	bk, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "booking not found")
	}
	return bk, nil
}

func (r *fakeBookingRepo) FindByIdempotencyKey(ctx context.Context, businessID uuid.UUID, key string) (*booking.Booking, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, bk := range r.items {
		if bk.BusinessID == businessID && bk.IdempotencyKey == key && key != "" {
			return bk, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "booking not found")
}

func (r *fakeBookingRepo) UpdateStatus(ctx context.Context, id uuid.UUID, status booking.Status) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if bk, ok := r.items[id]; ok {
		bk.Status = status
	}
	return nil
}

func (r *fakeBookingRepo) HasStaffConflict(ctx context.Context, staffID uuid.UUID, start, end time.Time, excludeBookingID *uuid.UUID) (bool, error) {
	return r.conflict, nil
}

func (r *fakeBookingRepo) HasBusinessConflict(ctx context.Context, businessID uuid.UUID, start, end time.Time, excludeBookingID *uuid.UUID) (bool, error) {
	return r.conflict, nil
}

func (r *fakeBookingRepo) ListActiveBetween(ctx context.Context, businessID uuid.UUID, from, to time.Time) ([]booking.Booking, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conflict {
		// A blanket conflict is expressed as one booking covering the window.
		return []booking.Booking{{
			ID: uuid.New(), BusinessID: businessID, StartTime: from, EndTime: to, Status: booking.StatusConfirmed,
		}}, nil
	}
	items := []booking.Booking{}
	for _, bk := range r.active {
		if bk.BusinessID == businessID && bk.StartTime.Before(to) && bk.EndTime.After(from) {
			items = append(items, bk)
		}
	}
	return items, nil
}

func (r *fakeBookingRepo) List(ctx context.Context, filter booking.ListFilter) ([]booking.Booking, int, error) {
	return nil, 0, nil
}

type fakeFileRepo struct {
	items map[uuid.UUID]*file.File
}

func (r *fakeFileRepo) Create(ctx context.Context, item *file.File) error {
	if r.items == nil {
		r.items = map[uuid.UUID]*file.File{}
	}
	r.items[item.ID] = item
	return nil
}

func (r *fakeFileRepo) FindByID(ctx context.Context, id uuid.UUID) (*file.File, error) {
	item, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "file not found")
	}
	return item, nil
}

type fakeOTPRepo struct {
	mu         sync.Mutex
	challenges []*otp.Challenge
}

func (r *fakeOTPRepo) Create(ctx context.Context, challenge *otp.Challenge) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	copied := *challenge
	r.challenges = append(r.challenges, &copied)
	return nil
}

func (r *fakeOTPRepo) FindLatest(ctx context.Context, phone string, purpose otp.Purpose) (*otp.Challenge, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for index := len(r.challenges) - 1; index >= 0; index-- {
		item := r.challenges[index]
		if item.Phone == phone && item.Purpose == purpose && item.VerifiedAt == nil {
			return item, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "OTP challenge not found")
}

func (r *fakeOTPRepo) CountRecentByPhone(ctx context.Context, phone string, since time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, item := range r.challenges {
		if item.Phone == phone && !item.CreatedAt.Before(since) {
			count++
		}
	}
	return count, nil
}

func (r *fakeOTPRepo) CountRecentByIP(ctx context.Context, ip string, since time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ip == "" {
		return 0, nil
	}
	count := 0
	for _, item := range r.challenges {
		if item.RequestIP == ip && !item.CreatedAt.Before(since) {
			count++
		}
	}
	return count, nil
}

func (r *fakeOTPRepo) IncrementAttempts(ctx context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, item := range r.challenges {
		if item.ID == id {
			item.Attempts++
		}
	}
	return nil
}

func (r *fakeOTPRepo) MarkVerified(ctx context.Context, id uuid.UUID, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, item := range r.challenges {
		if item.ID == id {
			if item.VerifiedAt != nil {
				return false, nil
			}
			stamp := at
			item.VerifiedAt = &stamp
			return true, nil
		}
	}
	return false, nil
}

type fakeUserRepo struct {
	mu      sync.Mutex
	byID    map[uuid.UUID]*user.User
	byPhone map[string]*user.User
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{byID: map[uuid.UUID]*user.User{}, byPhone: map[string]*user.User{}}
}

func (r *fakeUserRepo) Create(ctx context.Context, u *user.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byID[u.ID] = u
	if u.Phone != "" {
		r.byPhone[u.Phone] = u
	}
	return nil
}

func (r *fakeUserRepo) FindByID(ctx context.Context, id uuid.UUID) (*user.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.byID[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "user not found")
	}
	return u, nil
}

func (r *fakeUserRepo) FindByUsername(ctx context.Context, username string) (*user.User, error) {
	return nil, apperror.New(apperror.NotFound, "user not found")
}

func (r *fakeUserRepo) FindByPhone(ctx context.Context, phone string) (*user.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.byPhone[phone]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "user not found")
	}
	return u, nil
}

func (r *fakeUserRepo) UpdateOTPProfile(ctx context.Context, id uuid.UUID, fullName string, verifiedAt time.Time) error {
	return nil
}

func (r *fakeUserRepo) List(ctx context.Context, filter user.ListFilter) ([]user.User, int, error) {
	return nil, 0, nil
}

type fakeSessionRepo struct {
	mu     sync.Mutex
	tokens map[string]*session.RefreshToken
}

func newFakeSessionRepo() *fakeSessionRepo {
	return &fakeSessionRepo{tokens: map[string]*session.RefreshToken{}}
}

func (r *fakeSessionRepo) Create(ctx context.Context, token *session.RefreshToken) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	copied := *token
	r.tokens[token.TokenHash] = &copied
	return nil
}

func (r *fakeSessionRepo) FindByHash(ctx context.Context, hash string) (*session.RefreshToken, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	token, ok := r.tokens[hash]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "refresh token not found")
	}
	copied := *token
	return &copied, nil
}

func (r *fakeSessionRepo) Rotate(ctx context.Context, currentID uuid.UUID, next *session.RefreshToken) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, token := range r.tokens {
		if token.ID != currentID {
			continue
		}
		if token.RevokedAt != nil {
			return apperror.New(apperror.NotFound, "refresh token is no longer valid")
		}
		now := time.Now().UTC()
		token.RevokedAt = &now
		token.ReplacedBy = &next.ID
		copied := *next
		r.tokens[next.TokenHash] = &copied
		return nil
	}
	return apperror.New(apperror.NotFound, "refresh token not found")
}

func (r *fakeSessionRepo) Revoke(ctx context.Context, id uuid.UUID, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, token := range r.tokens {
		if token.ID == id && token.RevokedAt == nil {
			stamp := at
			token.RevokedAt = &stamp
		}
	}
	return nil
}

func (r *fakeSessionRepo) RevokeAllForUser(ctx context.Context, userID uuid.UUID, at time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, token := range r.tokens {
		if token.UserID == userID && token.RevokedAt == nil {
			stamp := at
			token.RevokedAt = &stamp
			count++
		}
	}
	return count, nil
}

type fakeSMSRepo struct {
	mu       sync.Mutex
	messages []sms.Message
}

func (r *fakeSMSRepo) Enqueue(ctx context.Context, message *sms.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.messages {
		if message.DedupeKey != "" && existing.DedupeKey == message.DedupeKey {
			return nil
		}
	}
	r.messages = append(r.messages, *message)
	return nil
}

func (r *fakeSMSRepo) ClaimDue(ctx context.Context, now time.Time, limit int) ([]sms.Message, error) {
	return nil, nil
}

func (r *fakeSMSRepo) MarkSent(ctx context.Context, id uuid.UUID, result sms.Result, at time.Time) error {
	return nil
}

func (r *fakeSMSRepo) MarkFailed(ctx context.Context, id uuid.UUID, reason string, retryAt *time.Time) error {
	return nil
}

func (r *fakeSMSRepo) CancelForBooking(ctx context.Context, bookingID uuid.UUID, templates []sms.Template) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := []sms.Message{}
	for _, message := range r.messages {
		drop := false
		for _, template := range templates {
			if message.BookingID != nil && *message.BookingID == bookingID && message.Template == template {
				drop = true
				break
			}
		}
		if !drop {
			kept = append(kept, message)
		}
	}
	r.messages = kept
	return nil
}

func (r *fakeSMSRepo) ListByBooking(ctx context.Context, bookingID uuid.UUID) ([]sms.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []sms.Message{}
	for _, message := range r.messages {
		if message.BookingID != nil && *message.BookingID == bookingID {
			items = append(items, message)
		}
	}
	return items, nil
}

func (r *fakeSMSRepo) templates() []sms.Template {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []sms.Template{}
	for _, message := range r.messages {
		items = append(items, message.Template)
	}
	return items
}
