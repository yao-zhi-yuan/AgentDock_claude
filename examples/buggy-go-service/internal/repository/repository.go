// Package repository is the data layer of the example service. Only the service
// layer is permitted to import it — a handler that imports it directly is an
// architecture violation the Architecture Verifier (phase 6) must catch.
package repository

import "errors"

// ErrNotFound is returned when a user id is unknown.
var ErrNotFound = errors.New("user not found")

// User is a stored user record.
type User struct {
	ID   int
	Name string
}

// Repository is an in-memory user store (stands in for a database).
type Repository struct {
	users map[int]User
}

// New returns a repository seeded with a couple of users.
func New() *Repository {
	return &Repository{users: map[int]User{
		1: {ID: 1, Name: "Ada"},
		2: {ID: 2, Name: "Alan"},
	}}
}

// FindByID returns the user with id, or ErrNotFound.
func (r *Repository) FindByID(id int) (User, error) {
	u, ok := r.users[id]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}
