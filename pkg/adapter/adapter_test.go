package adapter

import "testing"

func TestSignInMarkMatchesNameAndHost(t *testing.T) {
	marks := []SignInMark{{Name: "at-main", Host: "music.amazon.com"}, {Name: "at-acb*", Host: "music.amazon.co.uk"}}
	for _, tc := range []struct {
		cookie Cookie
		want   bool
	}{
		{Cookie{Name: "at-main", Value: "v", Domain: ".amazon.com"}, true},
		{Cookie{Name: "at-main", Value: "v", Domain: "music.amazon.com"}, true},
		{Cookie{Name: "at-acbuk", Value: "v", Domain: ".amazon.co.uk"}, true},
		{Cookie{Name: "at-main", Value: "", Domain: ".amazon.com"}, false},
		{Cookie{Name: "at-main", Value: "v", Domain: "www.amazon.com"}, false},
		{Cookie{Name: "at-main", Value: "v", Domain: ".notamazon.com"}, false},
		{Cookie{Name: "at-main", Value: "v", Domain: ""}, false},
		{Cookie{Name: "at-acbuk", Value: "v", Domain: ".amazon.com"}, false},
		{Cookie{Name: "at-mainx", Value: "v", Domain: ".amazon.com"}, false},
	} {
		if got := SignedIn([]Cookie{tc.cookie}, marks); got != tc.want {
			t.Errorf("SignedIn(%+v) = %v, want %v", tc.cookie, got, tc.want)
		}
	}
}
