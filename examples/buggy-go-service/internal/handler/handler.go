// Package handler is the HTTP-ish entry layer. It must depend ONLY on the service
// layer. This file currently contains an ARCHITECTURE VIOLATION: it imports the
// repository directly (bypassing the service), which the Architecture Verifier
// flags even when unit tests pass. The "fix-handler-layer-violation" scenario
// requires routing through the service instead.
package handler

import (
	"fmt"

	// VIOLATION: handler must not import repository directly; go through service.
	"github.com/agentdock/agentdock-verify/examples/buggy-go-service/internal/repository"
)

// Handler serves user greetings.
type Handler struct {
	repo *repository.Repository
}

// New builds a Handler. NOTE: it wires the repository directly, which is the
// layering violation; the fixed version should take a *service.UserService.
func New(repo *repository.Repository) *Handler { return &Handler{repo: repo} }

// Greet returns a greeting for a user id by reaching straight into the
// repository — the architecture bug. The correct implementation delegates to the
// service layer's GreetUser.
func (h *Handler) Greet(id int) (string, error) {
	u, err := h.repo.FindByID(id)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Hi %s", u.Name), nil
}
