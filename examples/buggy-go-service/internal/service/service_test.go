package service

import "testing"

// TestNormalizeName encodes the intended behavior: the first letter is
// capitalized. It FAILS against the current buggy NormalizeName (which is a
// no-op), demonstrating the functional-bug scenario. The fix makes it pass.
func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		"ada":  "Ada",
		"alan": "Alan",
	}
	for in, want := range cases {
		if got := NormalizeName(in); got != want {
			t.Errorf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestGreetUser checks the correct business path works (this one passes).
func TestGreetUser(t *testing.T) {
	svc := New(newTestRepo(t))
	got, err := svc.GreetUser(1)
	if err != nil {
		t.Fatalf("GreetUser: %v", err)
	}
	if got != "Hello, Ada!" {
		t.Fatalf("GreetUser(1) = %q, want %q", got, "Hello, Ada!")
	}
}
