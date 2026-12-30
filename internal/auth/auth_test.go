package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/voidgrid/datenight/internal/config"
)

func set(t *testing.T, s *Signer, life time.Duration) *http.Cookie {
	t.Helper()
	w := httptest.NewRecorder()
	if err := s.Set(w, "a", "hello", life); err != nil {
		t.Fatal(err)
	}
	return w.Result().Cookies()[0]
}

func get(s *Signer, name string, c *http.Cookie) (string, bool) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(c)
	var v string
	ok := s.Get(r, name, &v)
	return v, ok
}

func TestSigner(t *testing.T) {
	s := NewSigner("secret", true)
	c := set(t, s, time.Hour) //nolint:gosec // G124: checked just below
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Errorf("cookie %+v", c)
	}
	if v, ok := get(s, "a", c); !ok || v != "hello" {
		t.Errorf("got %q %v", v, ok)
	}
	if set(t, NewSigner("secret", false), time.Hour).Secure {
		t.Error("secure_cookies off was ignored")
	}
	if _, ok := get(NewSigner("other", true), "a", c); ok {
		t.Error("accepted another key")
	}
	if _, ok := get(NewSigner("", true), "a", set(t, NewSigner("", true), time.Hour)); ok {
		t.Error("two made-up keys are the same")
	}
	if _, ok := get(s, "a", set(t, s, -time.Second)); ok {
		t.Error("accepted an old cookie")
	}
	name, value := c.Name, c.Value
	c.Name = "b"
	if _, ok := get(s, "b", c); ok {
		t.Error("accepted under another name")
	}
	c.Name, c.Value = name, "A"+value[1:]
	if _, ok := get(s, "a", c); ok {
		t.Error("accepted a changed value")
	}
}

func TestSiteURL(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "http://datenight.example.com/host_login", nil)
	o := NewOIDC(config.OIDC{}, "", nil)
	for header, want := range map[string]string{
		"":            "http://datenight.example.com",
		"https":       "https://datenight.example.com",
		"http, https": "https://datenight.example.com",
	} {
		r.Header.Set("X-Forwarded-Proto", header)
		if got := o.siteURL(r); got != want {
			t.Errorf("%q: got %s, want %s", header, got, want)
		}
	}
	if got := NewOIDC(config.OIDC{}, "https://games.example.com", nil).siteURL(r); got != "https://games.example.com" {
		t.Errorf("public_url was ignored: %s", got)
	}
}
