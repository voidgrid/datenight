package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/voidgrid/datenight/internal/config"
)

// CallbackPath is where the provider sends the browser back. It is registered with the provider.
const CallbackPath = "/oidc/callback"

const (
	loginCookie = "datenight_login"
	loginLife   = 10 * time.Minute
)

// OIDC logs hosts in.
type OIDC struct {
	config    config.OIDC
	publicURL string
	signer    *Signer
	client    *http.Client

	mu       sync.Mutex
	provider *oidc.Provider
}

// NewOIDC sets up a login. It does not contact the provider until someone logs in, so the site also
// starts when the provider is down.
func NewOIDC(c config.OIDC, publicURL string, signer *Signer) *OIDC {
	return &OIDC{config: c, publicURL: publicURL, signer: signer, client: &http.Client{Timeout: 15 * time.Second}}
}

// login is what has to match when the browser comes back.
type login struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"p"`
	Callback string `json:"c"`
}

// connect reads the provider's settings, once.
func (o *OIDC) connect() (*oidc.Provider, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider == nil {
		// Not the request's context: the provider keeps it to fetch keys later.
		p, err := oidc.NewProvider(oidc.ClientContext(context.Background(), o.client), o.config.IssuerURL)
		if err != nil {
			return nil, fmt.Errorf("cannot read the provider at %s: %w", o.config.IssuerURL, err)
		}
		o.provider = p
	}
	return o.provider, nil
}

func (o *OIDC) oauth(p *oidc.Provider, callback string) *oauth2.Config {
	endpoint := p.Endpoint()
	endpoint.AuthStyle = oauth2.AuthStyleInParams
	return &oauth2.Config{
		ClientID: o.config.ClientID, ClientSecret: o.config.ClientSecret, Endpoint: endpoint,
		RedirectURL: callback, Scopes: []string{oidc.ScopeOpenID, "email", "profile"},
	}
}

// Begin returns the provider's page to send the browser to.
func (o *OIDC) Begin(w http.ResponseWriter, r *http.Request) (string, error) {
	p, err := o.connect()
	if err != nil {
		return "", err
	}
	l := login{
		State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(),
		Callback: o.siteURL(r) + CallbackPath,
	}
	if err := o.signer.Set(w, loginCookie, l, loginLife); err != nil {
		return "", err
	}
	return o.oauth(p, l.Callback).AuthCodeURL(l.State, oidc.Nonce(l.Nonce), oauth2.S256ChallengeOption(l.Verifier)), nil
}

// Finish checks what the provider sent back and returns the user's name there, which may be empty.
func (o *OIDC) Finish(w http.ResponseWriter, r *http.Request) (string, error) {
	var l login
	if !o.signer.Get(r, loginCookie, &l) || l.State == "" || r.FormValue("state") != l.State {
		return "", errors.New("this browser did not begin that login, or took too long")
	}
	o.signer.Clear(w, loginCookie)
	code := r.FormValue("code")
	if code == "" {
		return "", errors.New("the provider refused the login")
	}
	p, err := o.connect()
	if err != nil {
		return "", err
	}
	ctx := oidc.ClientContext(r.Context(), o.client)
	token, err := o.oauth(p, l.Callback).Exchange(ctx, code, oauth2.VerifierOption(l.Verifier))
	if err != nil {
		return "", fmt.Errorf("exchange: %w", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return "", errors.New("the provider sent no ID token")
	}
	id, err := p.Verifier(&oidc.Config{ClientID: o.config.ClientID}).Verify(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("ID token: %w", err)
	}
	if id.Nonce != l.Nonce {
		return "", errors.New("the ID token does not belong to this login")
	}
	return o.username(ctx, p, id, token), nil
}

// username is only used to fill in a form, so not having one is fine.
func (o *OIDC) username(ctx context.Context, p *oidc.Provider, id *oidc.IDToken, token *oauth2.Token) string {
	var claims struct {
		Username string `json:"preferred_username"`
	}
	if id.Claims(&claims) == nil && claims.Username != "" {
		return claims.Username
	}
	info, err := p.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil || info.Subject != id.Subject || info.Claims(&claims) != nil {
		return ""
	}
	return claims.Username
}

// siteURL is the address of this site as the browser sees it.
func (o *OIDC) siteURL(r *http.Request) string {
	if o.publicURL != "" {
		return o.publicURL
	}
	scheme := "http"
	// With several proxies, the last value is from the one nearest to us.
	forwarded := strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")
	if r.TLS != nil || strings.TrimSpace(forwarded[len(forwarded)-1]) == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
