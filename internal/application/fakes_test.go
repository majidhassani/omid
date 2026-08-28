package application

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/billing"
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

func (r *fakeBusinessRepo) ListAdmin(ctx context.Context, filter business.AdminFilter) ([]business.Business, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []business.Business{}
	for _, item := range r.items {
		if filter.Status != nil && item.Status != *filter.Status {
			continue
		}
		if filter.Published != nil && item.Published != *filter.Published {
			continue
		}
		if search := strings.ToLower(strings.TrimSpace(filter.Search)); search != "" &&
			!strings.Contains(strings.ToLower(item.Name), search) &&
			!strings.Contains(strings.ToLower(item.Slug), search) {
			continue
		}
		items = append(items, *item)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Slug < items[j].Slug })
	return items, len(items), nil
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
	mu    sync.Mutex
	items map[uuid.UUID]*staff.StaffMember
	// upcoming stands in for the count of future appointments a member holds.
	upcoming int
}

func (r *fakeStaffRepo) Create(ctx context.Context, member *staff.StaffMember) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items == nil {
		r.items = map[uuid.UUID]*staff.StaffMember{}
	}
	// The partial unique index on (business_id, name) among active members is
	// what really refuses a repeated default staff member; the fake mirrors it.
	for _, existing := range r.items {
		if existing.BusinessID == member.BusinessID && existing.Active &&
			strings.EqualFold(strings.TrimSpace(existing.Name), strings.TrimSpace(member.Name)) {
			return apperror.NewDetailed(apperror.Conflict, "STAFF_NAME_TAKEN",
				"an active staff member with this name already exists", nil)
		}
	}
	copied := *member
	r.items[member.ID] = &copied
	return nil
}

func (r *fakeStaffRepo) Update(ctx context.Context, member *staff.StaffMember) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[member.ID]; !ok {
		return apperror.New(apperror.NotFound, "staff not found")
	}
	copied := *member
	r.items[member.ID] = &copied
	return nil
}

func (r *fakeStaffRepo) FindByID(ctx context.Context, id uuid.UUID) (*staff.StaffMember, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	member, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "staff not found")
	}
	copied := *member
	return &copied, nil
}

func (r *fakeStaffRepo) CountActiveBookings(ctx context.Context, staffID uuid.UUID, from time.Time) (int, error) {
	return r.upcoming, nil
}

func (r *fakeStaffRepo) ListByBusiness(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]staff.StaffMember, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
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

// Create mirrors what the database does: the advisory lock serialises writes
// for one business, then the in-transaction check rejects anything that
// overlaps once the appointment gap is applied on both sides.
func (r *fakeBookingRepo) Create(ctx context.Context, bk *booking.Booking, guard booking.Guard) error {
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
	gap := time.Duration(guard.GapMinutes) * time.Minute
	windowStart := bk.StartTime.Add(-gap)
	windowEnd := bk.EndTime.Add(gap)
	for _, existing := range r.active {
		if existing.BusinessID != bk.BusinessID || existing.ID == bk.ID {
			continue
		}
		if existing.Status != booking.StatusPending && existing.Status != booking.StatusConfirmed {
			continue
		}
		// An unassigned booking occupies the business as a whole, on either
		// side of the comparison.
		competes := bk.StaffID == nil || existing.StaffID == nil || *existing.StaffID == *bk.StaffID
		if competes && existing.StartTime.Before(windowEnd) && existing.EndTime.After(windowStart) {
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

// ApplyReceipt mirrors the repository: it matches on the provider's own
// message id, so a replayed or unknown callback changes nothing.
func (r *fakeSMSRepo) ApplyReceipt(ctx context.Context, receipt sms.Receipt) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	matched := false
	for index := range r.messages {
		message := &r.messages[index]
		if message.ProviderMessageID == "" || message.ProviderMessageID != receipt.ProviderMessageID {
			continue
		}
		if receipt.Provider != "" && message.Provider != "" && message.Provider != receipt.Provider {
			continue
		}
		if message.Status == sms.StatusCancelled {
			continue
		}
		message.ProviderStatus = receipt.ProviderStatus
		switch {
		case receipt.Delivered:
			at := receipt.At
			message.Status = sms.StatusDelivered
			message.DeliveredAt = &at
		case receipt.Failed:
			message.Status = sms.StatusFailed
			message.LastError = receipt.FailureReason
		}
		matched = true
	}
	return matched, nil
}

func (r *fakeSMSRepo) List(ctx context.Context, filter sms.ListFilter) ([]sms.Message, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []sms.Message{}
	for _, message := range r.messages {
		if filter.Status != nil && message.Status != *filter.Status {
			continue
		}
		if filter.Template != nil && message.Template != *filter.Template {
			continue
		}
		items = append(items, message)
	}
	return items, len(items), nil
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

// ownerActor labels a change made by a business owner. Tests that are not about
// the audit trail still have to say who acted.
func ownerActor(id uuid.UUID) Actor {
	return UserActor(id, user.RoleBusinessOwner, "127.0.0.1")
}

func adminActor(id uuid.UUID) Actor {
	return UserActor(id, user.RoleAdmin, "127.0.0.1")
}

// fakePlanRepo serves the three plans the migration seeds.
type fakePlanRepo struct {
	items map[uuid.UUID]*billing.Plan
}

func newFakePlanRepo(plans ...*billing.Plan) *fakePlanRepo {
	repo := &fakePlanRepo{items: map[uuid.UUID]*billing.Plan{}}
	for _, plan := range plans {
		repo.items[plan.ID] = plan
	}
	return repo
}

func (r *fakePlanRepo) List(ctx context.Context, activeOnly bool) ([]billing.Plan, error) {
	items := []billing.Plan{}
	for _, plan := range r.items {
		if activeOnly && !plan.Active {
			continue
		}
		items = append(items, *plan)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].SortOrder < items[j].SortOrder })
	return items, nil
}

func (r *fakePlanRepo) FindByID(ctx context.Context, id uuid.UUID) (*billing.Plan, error) {
	plan, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "plan not found")
	}
	return plan, nil
}

func (r *fakePlanRepo) FindByCode(ctx context.Context, code string) (*billing.Plan, error) {
	for _, plan := range r.items {
		if strings.EqualFold(plan.Code, code) {
			return plan, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "plan not found")
}

// fakePaymentRepo mirrors the once-only status transitions the real table
// enforces with a conditional UPDATE.
type fakePaymentRepo struct {
	mu    sync.Mutex
	items map[uuid.UUID]*billing.Payment
}

func newFakePaymentRepo() *fakePaymentRepo {
	return &fakePaymentRepo{items: map[uuid.UUID]*billing.Payment{}}
}

func (r *fakePaymentRepo) Create(ctx context.Context, payment *billing.Payment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.items {
		if existing.BusinessID == payment.BusinessID && payment.IdempotencyKey != "" &&
			existing.IdempotencyKey == payment.IdempotencyKey {
			return apperror.NewDetailed(apperror.Conflict, "IDEMPOTENCY_KEY_IN_USE", "duplicate key", nil)
		}
	}
	copied := *payment
	r.items[payment.ID] = &copied
	return nil
}

func (r *fakePaymentRepo) FindByID(ctx context.Context, id uuid.UUID) (*billing.Payment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	payment, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "payment not found")
	}
	copied := *payment
	return &copied, nil
}

func (r *fakePaymentRepo) FindByIdempotencyKey(ctx context.Context, businessID uuid.UUID, key string) (*billing.Payment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, payment := range r.items {
		if payment.BusinessID == businessID && key != "" && payment.IdempotencyKey == key {
			copied := *payment
			return &copied, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "payment not found")
}

func (r *fakePaymentRepo) FindByProviderReference(ctx context.Context, provider, reference string) (*billing.Payment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, payment := range r.items {
		if payment.Provider == provider && reference != "" && payment.ProviderReference == reference {
			copied := *payment
			return &copied, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "payment not found")
}

func (r *fakePaymentRepo) SetCheckoutSession(ctx context.Context, id uuid.UUID, session billing.CheckoutSession) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	payment, ok := r.items[id]
	if !ok {
		return apperror.New(apperror.NotFound, "payment not found")
	}
	payment.ProviderReference = session.Reference
	payment.RedirectURL = session.RedirectURL
	return nil
}

func (r *fakePaymentRepo) MarkSucceeded(ctx context.Context, id uuid.UUID, providerPaymentID string, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	payment, ok := r.items[id]
	if !ok {
		return false, apperror.New(apperror.NotFound, "payment not found")
	}
	if payment.Status != billing.PaymentPending {
		return false, nil
	}
	stamp := at
	payment.Status = billing.PaymentSucceeded
	payment.ProviderPaymentID = providerPaymentID
	payment.PaidAt = &stamp
	return true, nil
}

func (r *fakePaymentRepo) MarkFailed(ctx context.Context, id uuid.UUID, status billing.PaymentStatus, reason string, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	payment, ok := r.items[id]
	if !ok {
		return false, apperror.New(apperror.NotFound, "payment not found")
	}
	if payment.Status != billing.PaymentPending {
		return false, nil
	}
	payment.Status = status
	payment.FailureReason = reason
	return true, nil
}

func (r *fakePaymentRepo) ListByBusiness(ctx context.Context, businessID uuid.UUID) ([]billing.Payment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []billing.Payment{}
	for _, payment := range r.items {
		if payment.BusinessID == businessID {
			items = append(items, *payment)
		}
	}
	return items, nil
}

// fakeSubscriptionRepo mirrors the unique payment_id index, which is what stops
// a replayed gateway success granting a second term.
type fakeSubscriptionRepo struct {
	mu    sync.Mutex
	items []billing.Subscription
}

func (r *fakeSubscriptionRepo) Create(ctx context.Context, subscription *billing.Subscription) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if subscription.PaymentID != nil {
		for _, existing := range r.items {
			if existing.PaymentID != nil && *existing.PaymentID == *subscription.PaymentID {
				return apperror.NewDetailed(apperror.Conflict, "SUBSCRIPTION_ALREADY_GRANTED",
					"this payment has already granted a subscription", nil)
			}
		}
	}
	r.items = append(r.items, *subscription)
	return nil
}

func (r *fakeSubscriptionRepo) FindByID(ctx context.Context, id uuid.UUID) (*billing.Subscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for index := range r.items {
		if r.items[index].ID == id {
			copied := r.items[index]
			return &copied, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "subscription not found")
}

func (r *fakeSubscriptionRepo) FindActive(ctx context.Context, businessID uuid.UUID, now time.Time) (*billing.Subscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var best *billing.Subscription
	for index := range r.items {
		item := r.items[index]
		if item.BusinessID != businessID || !item.Active(now) {
			continue
		}
		if best == nil || item.EndsAt.After(best.EndsAt) {
			copied := item
			best = &copied
		}
	}
	if best == nil {
		return nil, apperror.New(apperror.NotFound, "subscription not found")
	}
	return best, nil
}

func (r *fakeSubscriptionRepo) FindLatestEnd(ctx context.Context, businessID uuid.UUID, now time.Time) (*time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var latest *time.Time
	for index := range r.items {
		item := r.items[index]
		if item.BusinessID != businessID || item.Status != billing.SubscriptionActive || !item.EndsAt.After(now) {
			continue
		}
		if latest == nil || item.EndsAt.After(*latest) {
			endsAt := item.EndsAt
			latest = &endsAt
		}
	}
	return latest, nil
}

func (r *fakeSubscriptionRepo) FindByPaymentID(ctx context.Context, paymentID uuid.UUID) (*billing.Subscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for index := range r.items {
		if r.items[index].PaymentID != nil && *r.items[index].PaymentID == paymentID {
			copied := r.items[index]
			return &copied, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "subscription not found")
}

func (r *fakeSubscriptionRepo) ListByBusiness(ctx context.Context, businessID uuid.UUID) ([]billing.Subscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []billing.Subscription{}
	for _, item := range r.items {
		if item.BusinessID == businessID {
			items = append(items, item)
		}
	}
	return items, nil
}

func (r *fakeSubscriptionRepo) ExpireDue(ctx context.Context, now time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for index := range r.items {
		if r.items[index].Status == billing.SubscriptionActive && !r.items[index].EndsAt.After(now) {
			r.items[index].Status = billing.SubscriptionExpired
			count++
		}
	}
	return count, nil
}

// fakePromoRepo claims an allowance the way the real transaction does: the
// counter is incremented under the lock before any limit is judged, so two
// concurrent redemptions of the last use cannot both win.
type fakePromoRepo struct {
	mu            sync.Mutex
	codes         map[string]*billing.PromoCode
	redemptions   []billing.Redemption
	subscriptions *fakeSubscriptionRepo
}

func newFakePromoRepo(subscriptions *fakeSubscriptionRepo, codes ...*billing.PromoCode) *fakePromoRepo {
	repo := &fakePromoRepo{codes: map[string]*billing.PromoCode{}, subscriptions: subscriptions}
	for _, code := range codes {
		repo.codes[strings.ToUpper(code.Code)] = code
	}
	return repo
}

func (r *fakePromoRepo) FindByCode(ctx context.Context, code string) (*billing.PromoCode, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.codes[strings.ToUpper(strings.TrimSpace(code))]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "promo code not found")
	}
	copied := *item
	return &copied, nil
}

func (r *fakePromoRepo) Redeem(ctx context.Context, code billing.PromoCode, redemption *billing.Redemption, subscription *billing.Subscription) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	stored, ok := r.codes[strings.ToUpper(code.Code)]
	if !ok {
		return apperror.New(apperror.NotFound, "promo code not found")
	}
	now := redemption.CreatedAt
	if !stored.Active ||
		(stored.StartsAt != nil && now.Before(*stored.StartsAt)) ||
		(stored.ExpiresAt != nil && !now.Before(*stored.ExpiresAt)) ||
		(stored.MaxRedemptions != nil && stored.RedeemedCount >= *stored.MaxRedemptions) {
		return apperror.NewDetailed(apperror.Forbidden, billing.CodePromoUsedUp, "this code is no longer redeemable", nil)
	}
	stored.RedeemedCount++

	perUser, perBusiness := 0, 0
	for _, existing := range r.redemptions {
		if existing.PromoCodeID != stored.ID {
			continue
		}
		if existing.UserID == redemption.UserID {
			perUser++
		}
		if existing.BusinessID == redemption.BusinessID {
			perBusiness++
		}
	}
	if perUser >= stored.MaxPerUser {
		stored.RedeemedCount--
		return apperror.NewDetailed(apperror.Forbidden, billing.CodePromoAlready, "this account has already used this code", nil)
	}
	if perBusiness >= stored.MaxPerBusiness {
		stored.RedeemedCount--
		return apperror.NewDetailed(apperror.Forbidden, billing.CodePromoAlready, "this business has already used this code", nil)
	}

	if err := r.subscriptions.Create(ctx, subscription); err != nil {
		stored.RedeemedCount--
		return err
	}
	redemption.SubscriptionID = &subscription.ID
	r.redemptions = append(r.redemptions, *redemption)
	return nil
}

func (r *fakePromoRepo) CountRedemptionsByUser(ctx context.Context, promoCodeID, userID uuid.UUID) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, item := range r.redemptions {
		if item.PromoCodeID == promoCodeID && item.UserID == userID {
			count++
		}
	}
	return count, nil
}

func (r *fakePromoRepo) CountRedemptionsByBusiness(ctx context.Context, promoCodeID, businessID uuid.UUID) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, item := range r.redemptions {
		if item.PromoCodeID == promoCodeID && item.BusinessID == businessID {
			count++
		}
	}
	return count, nil
}

// fakeAuditRepo keeps the trail in memory so a test can assert what was
// recorded.
type fakeAuditRepo struct {
	mu     sync.Mutex
	events []audit.Event
}

func (r *fakeAuditRepo) Record(ctx context.Context, event *audit.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, *event)
	return nil
}

func (r *fakeAuditRepo) List(ctx context.Context, filter audit.ListFilter) ([]audit.Event, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []audit.Event{}
	for _, event := range r.events {
		if filter.BusinessID != nil && (event.BusinessID == nil || *event.BusinessID != *filter.BusinessID) {
			continue
		}
		if filter.Action != nil && event.Action != *filter.Action {
			continue
		}
		items = append(items, event)
	}
	return items, len(items), nil
}

// actions lists what the trail recorded, which is what most assertions need.
func (r *fakeAuditRepo) actions() []audit.Action {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []audit.Action{}
	for _, event := range r.events {
		items = append(items, event.Action)
	}
	return items
}

func (r *fakeAuditRepo) has(action audit.Action) bool {
	for _, recorded := range r.actions() {
		if recorded == action {
			return true
		}
	}
	return false
}
