package adapter

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const handle = "0123456789abcdef0123456789abcdef"

func TestValidHandleTakesOnlyTheServersHandles(t *testing.T) {
	for member, want := range map[string]bool{
		handle:                              true,
		"":                                  false,
		"0123456789ABCDEF0123456789ABCDEF":  false, // upper case
		"0123456789abcdef0123456789abcde":   false, // 31
		"../3456789abcdef0123456789abcdef":  false,
		"0123456789abcdef0123456789abcdefa": false, // 33
	} {
		if got := ValidHandle(member); got != want {
			t.Errorf("ValidHandle(%q) = %v", member, got)
		}
	}
}

type memberAccount struct {
	folder  string
	stopped bool
}

func TestMembersLoadsEachAccountOnceAndForgetsIt(t *testing.T) {
	dir := t.TempDir()
	errNoMember := errors.New("each member sets up Tunes for their own account")
	opened := 0
	m := &Members[*memberAccount]{Dir: dir, NoMember: errNoMember,
		Open: func(folder string) *memberAccount { opened++; return &memberAccount{folder: folder} },
		Stop: func(a *memberAccount) { a.stopped = true }}

	if _, err := m.Get("../escape"); !errors.Is(err, errNoMember) {
		t.Errorf("Get with a bad handle = %v", err)
	}
	a, err := m.Get(handle)
	if err != nil || a.folder != filepath.Join(dir, "members", handle) {
		t.Fatalf("Get = %+v, %v", a, err)
	}
	if again, _ := m.Get(handle); again != a || opened != 1 {
		t.Errorf("a second Get opened the account again (%d opens)", opened)
	}

	if err := os.MkdirAll(a.folder, 0o700); err != nil {
		t.Fatal(err)
	}
	changed := m.Changed()
	if err := m.Forget(handle); err != nil {
		t.Fatal(err)
	}
	if !a.stopped {
		t.Error("Forget left the account running")
	}
	if _, err := os.Stat(a.folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Forget left the member's folder: %v", err)
	}
	select {
	case <-changed:
	default:
		t.Error("Forget did not announce the change")
	}
	if b, _ := m.Get(handle); b == a || opened != 2 {
		t.Error("after Forget, the member's old account was served")
	}
	m.Close()
	if b, _ := m.Get(handle); !b.stopped {
		t.Error("Close left an account running")
	}
}

func TestWebSignInKeepsASignedInJarAndWhyItWasLost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "members", handle, "session.json")
	marks := []SignInMark{{Name: "sid", Host: "music.example"}}
	errNotSignedIn := errors.New("Tunes didn't finish signing you in")
	s := OpenWebSignIn(path, marks, errNotSignedIn)
	if s.SignedIn() {
		t.Error("an empty sign-in is signed in")
	}
	if err := s.SignIn(`[{"name":"other","value":"x","domain":".example"}]`); !errors.Is(err, errNotSignedIn) {
		t.Errorf("a jar without the mark = %v", err)
	}
	if err := s.SignIn(`[{"name":"sid","value":"x","domain":".example"}]`); err != nil {
		t.Fatal(err)
	}
	if reopened := OpenWebSignIn(path, marks, errNotSignedIn); !reopened.SignedIn() || len(reopened.Cookies()) != 1 {
		t.Errorf("the sign-in did not survive reopening: %+v", reopened.Cookies())
	}
	if err := s.SignOut("Tunes signed you out"); err != nil {
		t.Fatal(err)
	}
	reopened := OpenWebSignIn(path, marks, errNotSignedIn)
	if reopened.SignedIn() || reopened.Lost() != "Tunes signed you out" {
		t.Errorf("after signing out: signed in %v, lost %q", reopened.SignedIn(), reopened.Lost())
	}
}

func TestWebSignInReadsAFileWrittenWithCapitalizedKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "amazonmusic.json")
	if err := os.WriteFile(path, []byte(`{"Cookies":[{"name":"sid","value":"x","domain":".example"}],"Lost":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !OpenWebSignIn(path, []SignInMark{{Name: "sid", Host: "music.example"}}, nil).SignedIn() {
		t.Error("a sign-in kept with capitalized keys was not read")
	}
}
