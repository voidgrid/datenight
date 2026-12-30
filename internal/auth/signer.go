// Package auth signs what the browser keeps for us, and logs hosts in with OIDC.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Signer keeps values in cookies that the browser can read but not change.
type Signer struct {
	key    []byte
	secure bool
}

// NewSigner uses secret as the key. Without one it makes up a key, which lasts until the next restart.
func NewSigner(secret string, secure bool) *Signer {
	if secret == "" {
		secret = rand.Text()
	}
	return &Signer{key: []byte(secret), secure: secure}
}

type envelope struct {
	Expires int64           `json:"e"`
	Value   json.RawMessage `json:"v"`
}

// sign covers the cookie's name, so one cookie's value cannot be used in another.
func (s *Signer) sign(name, body string) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte("datenight cookie\x00" + name + "\x00" + body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Set stores v in a cookie, valid for the given time. The browser drops it when it closes.
func (s *Signer) Set(w http.ResponseWriter, name string, v any, life time.Duration) error {
	value, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data, err := json.Marshal(envelope{Expires: time.Now().Add(life).Unix(), Value: value})
	if err != nil {
		return err
	}
	body := base64.RawURLEncoding.EncodeToString(data)
	http.SetCookie(w, s.cookie(name, body+"."+s.sign(name, body), 0))
	return nil
}

// Get reads a cookie into v, and reports whether it was there, untouched and still valid.
func (s *Signer) Get(r *http.Request, name string, v any) bool {
	c, err := r.Cookie(name)
	if err != nil {
		return false
	}
	body, sum, ok := strings.Cut(c.Value, ".")
	if !ok || !hmac.Equal([]byte(sum), []byte(s.sign(name, body))) {
		return false
	}
	data, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return false
	}
	var e envelope
	if json.Unmarshal(data, &e) != nil || time.Now().Unix() >= e.Expires {
		return false
	}
	return json.Unmarshal(e.Value, v) == nil
}

// Clear removes a cookie.
func (s *Signer) Clear(w http.ResponseWriter, name string) {
	http.SetCookie(w, s.cookie(name, "", -1))
}

func (s *Signer) cookie(name, value string, maxAge int) *http.Cookie {
	// Lax, not Strict: the browser comes back from the login provider's site.
	return &http.Cookie{ //nolint:gosec // G124: Secure is the secure_cookies setting, on by default
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode,
	}
}
