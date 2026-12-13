package adapter

import (
	"os"
	"path/filepath"
	"sync"
)

// ValidHandle reports whether member is a member handle as the server issues
// it: 32 lowercase hexadecimal characters, so it can name a folder.
func ValidHandle(member string) bool {
	if len(member) != 32 {
		return false
	}
	for i := 0; i < len(member); i++ {
		if c := member[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Members holds the accounts of an adapter whose members each use their own.
// A member's account is loaded from its folder, members/HANDLE in the data
// folder, the first time a request names the member, and is kept until
// Forget or Close. Its change notice is what Status hands the server.
//
// Set Dir, NoMember and Open before first use; the zero value is otherwise
// ready.
type Members[A any] struct {
	// Dir is the adapter's data folder.
	Dir string
	// NoMember is the error for a request without a valid member handle,
	// worded for the member, such as "each member sets up Tones for their
	// own account".
	NoMember error
	// Open loads the account kept in folder, which may not exist yet: an
	// account with nothing saved is one not set up.
	Open func(folder string) A
	// Stop stops what an account runs, such as its Chrome. Nil when an
	// account runs nothing.
	Stop func(A)

	mu       sync.Mutex
	accounts map[string]A
	changed  Notifier
}

// Get returns member's account, loading it the first time.
func (m *Members[A]) Get(member string) (A, error) {
	var zero A
	if !ValidHandle(member) {
		return zero, m.NoMember
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.accounts[member]; ok {
		return a, nil
	}
	if m.accounts == nil {
		m.accounts = map[string]A{}
	}
	a := m.Open(m.Folder(member))
	m.accounts[member] = a
	return a, nil
}

// Folder is member's folder in the data folder.
func (m *Members[A]) Folder(member string) string {
	return filepath.Join(m.Dir, "members", member)
}

// Forget stops member's account, deletes their folder and announces the
// change.
func (m *Members[A]) Forget(member string) error {
	if !ValidHandle(member) {
		return m.NoMember
	}
	m.mu.Lock()
	a, ok := m.accounts[member]
	delete(m.accounts, member)
	m.mu.Unlock()
	if ok && m.Stop != nil {
		m.Stop(a)
	}
	err := os.RemoveAll(m.Folder(member))
	m.Notify()
	return err
}

// Close stops every account loaded so far.
func (m *Members[A]) Close() {
	if m.Stop == nil {
		return
	}
	m.mu.Lock()
	accounts := make([]A, 0, len(m.accounts))
	for _, a := range m.accounts {
		accounts = append(accounts, a)
	}
	m.mu.Unlock()
	for _, a := range accounts {
		m.Stop(a)
	}
}

// Changed returns a channel closed by the next Notify. Status takes it before
// reading the state it reports, so a change made while it reads is not lost.
func (m *Members[A]) Changed() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.changed.Wait()
}

// Notify announces that what some member sees has changed.
func (m *Members[A]) Notify() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.changed.Notify()
}
