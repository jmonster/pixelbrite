package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// WebSignIn is one member's sign-in from a web_sign_in step, kept in a file
// in their folder: the cookie jar their browser held when they finished
// signing in, which seeds their Chrome profile, and why the service signed
// them out, shown on the step until they sign in again.
type WebSignIn struct {
	path        string
	marks       []SignInMark
	notSignedIn error
	mu          sync.Mutex
	saved       savedWebSignIn
}

type savedWebSignIn struct {
	Cookies []Cookie `json:"cookies"`
	Lost    string   `json:"lost,omitempty"`
}

// OpenWebSignIn reads the sign-in kept at path, if any. marks are the
// cookies that show a jar is signed in (the step's SignedIn); notSignedIn is
// the error for a jar without them, worded for the member.
func OpenWebSignIn(path string, marks []SignInMark, notSignedIn error) *WebSignIn {
	s := &WebSignIn{path: path, marks: marks, notSignedIn: notSignedIn}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s.saved)
	}
	return s
}

// SignedIn reports whether the kept jar holds a sign-in.
func (s *WebSignIn) SignedIn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SignedIn(s.saved.Cookies, s.marks)
}

// Cookies is a copy of the kept jar.
func (s *WebSignIn) Cookies() []Cookie {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Cookie(nil), s.saved.Cookies...)
}

// Lost is why the service signed the member out, or "".
func (s *WebSignIn) Lost() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saved.Lost
}

// SignIn keeps the jar a web_sign_in step sent, refusing one that is not
// signed in.
func (s *WebSignIn) SignIn(value string) error {
	cookies, err := ParseCookies(value)
	if err != nil {
		return err
	}
	if !SignedIn(cookies, s.marks) {
		return s.notSignedIn
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(savedWebSignIn{Cookies: cookies})
}

// SignOut forgets the jar. reason, when set, is kept as Lost.
func (s *WebSignIn) SignOut(reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(savedWebSignIn{Lost: reason})
}

// save writes saved and keeps it; callers hold s.mu.
func (s *WebSignIn) save(saved savedWebSignIn) error {
	b, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(s.path, b, 0o600); err != nil {
		return err
	}
	s.saved = saved
	return nil
}
