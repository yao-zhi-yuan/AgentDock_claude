package service

import (
	"testing"

	"github.com/agentdock/agentdock-verify/examples/buggy-go-service/internal/repository"
)

// newTestRepo returns the seeded example repository for service tests.
func newTestRepo(t *testing.T) *repository.Repository {
	t.Helper()
	return repository.New()
}
