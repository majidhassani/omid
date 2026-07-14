package user

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type Role string

const (
	RoleCustomer      Role = "CUSTOMER"
	RoleBusinessOwner Role = "BUSINESS_OWNER"
	RoleStaff         Role = "STAFF"
	RoleAdmin         Role = "ADMIN"
)

type User struct {
	ID              uuid.UUID  `json:"id"`
	Username        string     `json:"username"`
	Phone           string     `json:"phone"`
	PasswordHash    string     `json:"-"`
	FullName        string     `json:"full_name"`
	Role            Role       `json:"role"`
	PhoneVerifiedAt *time.Time `json:"phone_verified_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	DeletedAt       *time.Time `json:"deleted_at,omitempty"`
}

func NewWithPhone(phone, fullName string, role Role) (*User, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return nil, apperror.New(apperror.Invalid, "phone is required")
	}
	if role != RoleBusinessOwner {
		return nil, apperror.New(apperror.Invalid, "OTP registration is only available for business owners")
	}
	now := time.Now().UTC()
	return &User{
		ID: uuid.New(), Username: "phone:" + phone, Phone: phone, FullName: strings.TrimSpace(fullName),
		Role: role, PhoneVerifiedAt: &now, CreatedAt: now, UpdatedAt: now,
	}, nil
}

type ListFilter struct {
	Role       *Role
	Pagination pagination.Page
}

func New(username, passwordHash, fullName string, role Role) (*User, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	fullName = strings.TrimSpace(fullName)
	if username == "" {
		return nil, apperror.New(apperror.Invalid, "username is required")
	}
	if passwordHash == "" {
		return nil, apperror.New(apperror.Invalid, "password hash is required")
	}
	if !role.Valid() {
		return nil, apperror.New(apperror.Invalid, "invalid user role")
	}
	now := time.Now().UTC()
	return &User{
		ID:           uuid.New(),
		Username:     username,
		PasswordHash: passwordHash,
		FullName:     fullName,
		Role:         role,
		CreatedAt:    now,
		UpdatedAt:    now,
	}, nil
}

func ParseRole(raw string) (Role, error) {
	role := Role(strings.ToUpper(strings.TrimSpace(raw)))
	if role == "" {
		return RoleCustomer, nil
	}
	if !role.Valid() {
		return "", apperror.New(apperror.Invalid, "invalid user role")
	}
	return role, nil
}

func (r Role) Valid() bool {
	switch r {
	case RoleCustomer, RoleBusinessOwner, RoleStaff, RoleAdmin:
		return true
	default:
		return false
	}
}
