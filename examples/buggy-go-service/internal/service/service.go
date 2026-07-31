// Package service is the business layer. It is the ONLY layer allowed to import
// the repository. Handlers must go through the service, never the repository
// directly (enforced by the Architecture Verifier in phase 6).
package service

import (
	"strings"

	"github.com/agentdock/agentdock-verify/examples/buggy-go-service/internal/repository"
)

// UserService exposes user operations to the handler layer.
type UserService struct {
	repo *repository.Repository
}

// New builds a UserService over a repository.
func New(repo *repository.Repository) *UserService { return &UserService{repo: repo} }

// GreetUser returns a greeting for the user with id. This is the CORRECT
// business logic the handler should call through.
func (s *UserService) GreetUser(id int) (string, error) {
	u, err := s.repo.FindByID(id)
	if err != nil {
		return "", err
	}
	return "Hello, " + u.Name + "!", nil
}

// NormalizeName is a small helper with a FUNCTIONAL BUG the unit test catches:
// it is supposed to upper-case the first letter, but returns the name unchanged.
// The bug scenario "fix-unit-test-happy-path" targets this.
func NormalizeName(name string) string {
	// BUG: should capitalize the first rune; currently a no-op.
	_ = strings.ToUpper
	return name
}
