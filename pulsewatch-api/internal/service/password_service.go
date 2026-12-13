package service

import (
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

const defaultBcryptCost = 12

// PasswordService handles secure password hashing and constant-time verification.
type PasswordService struct {
	cost      int
	dummyHash []byte
}

// NewPasswordService creates a PasswordService using standard production bcrypt cost (12).
func NewPasswordService() *PasswordService {
	return NewPasswordServiceWithCost(defaultBcryptCost)
}

// NewPasswordServiceWithCost creates a PasswordService with an explicit bcrypt work factor.
func NewPasswordServiceWithCost(cost int) *PasswordService {
	if cost < bcrypt.MinCost || cost > bcrypt.MaxCost {
		cost = defaultBcryptCost
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("pulsewatch-dummy-timing-equalizer"), cost)
	if err != nil {
		dummy = []byte("$2a$12$R9h/cIPz0gi.URNNX3kh2OPST9/PgBkqquzi.Ss7KIUgO2t0jWMUW")
	}
	return &PasswordService{
		cost:      cost,
		dummyHash: dummy,
	}
}

// HashPassword generates a bcrypt hash of the given plaintext password.
func (s *PasswordService) HashPassword(password string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), s.cost)
	if err != nil {
		return "", fmt.Errorf("failed to hash password: %w", err)
	}
	return string(bytes), nil
}

// ComparePassword compares a bcrypt hashed password with its possible plaintext equivalent.
func (s *PasswordService) ComparePassword(hashedPassword, password string) error {
	return bcrypt.CompareHashAndPassword([]byte(hashedPassword), []byte(password))
}

// DummyCompare performs a dummy bcrypt verification to equalize timing when a user email is not found.
func (s *PasswordService) DummyCompare(password string) {
	_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(password))
}
