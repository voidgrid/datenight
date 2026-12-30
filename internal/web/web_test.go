package web

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/voidgrid/datenight/internal/auth"
	"github.com/voidgrid/datenight/internal/config"
	"github.com/voidgrid/datenight/internal/game"
	"github.com/voidgrid/datenight/internal/media"
	"github.com/voidgrid/datenight/internal/store"
)

type zero struct{}

func (zero) IntN(int) int { return 0 }

const testSecret = "test-secret"

// site starts a server with one action and one awkwardly named picture.
func site(t *testing.T, login *config.OIDC) (*httptest.Server, *Server) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "images/kiss/1"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "images/kiss/1/it's (a) pic.webp"), []byte("picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	images, err := media.Open(filepath.Join(dir, "images"), []string{"kiss"})
	if err != nil {
		t.Fatal(err)
	}
	games, err := store.Open(t.Context(), filepath.Join(dir, "games.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = games.Close() })
	s := &Server{
		Store: games, Images: images, Signer: auth.NewSigner(testSecret, false),
		Rules: &game.Rules{
			Actions: map[string]config.Action{"kiss": {Description: "A <kiss>.", Weight: 1, Level: 1}},
			Media:   images, Rand: zero{}, Progression: config.Progression{NewLevelMultiplier: 3, ActionsPerLevelPerPlayer: 1},
		},
	}
	if login != nil {
		s.OIDC = auth.NewOIDC(*login, "", s.Signer)
	}
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts, s
}

// browser follows redirects and keeps cookies.
type browser struct {
	t    *testing.T
	base string
	c    *http.Client
}

func newBrowser(t *testing.T, base string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{t, base, &http.Client{Jar: jar}}
}

type page struct {
	status int
	path   string
	body   string
}

func (b *browser) read(r *http.Response, err error) page {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	return page{r.StatusCode, r.Request.URL.Path, string(body)}
}

func (b *browser) get(path string) page {
	b.t.Helper()
	return b.read(b.c.Get(b.base + path))
}

func (b *browser) post(path string, pairs ...string) page {
	b.t.Helper()
	form := url.Values{}
	for pair := range slices.Chunk(pairs, 2) {
		form.Set(pair[0], pair[1])
	}
	return b.read(b.c.PostForm(b.base+path, form))
}

func (p page) want(t *testing.T, status int, path string, texts ...string) {
	t.Helper()
	if p.status != status || p.path != path {
		t.Fatalf("got %d at %s, want %d at %s: %s", p.status, p.path, status, path, p.body)
	}
	for _, text := range texts {
		if !strings.Contains(p.body, text) {
			t.Fatalf("%s does not have %q:\n%s", path, text, p.body)
		}
	}
}

func (p page) lacks(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(p.body, text) {
			t.Fatalf("%s should not have %q", p.path, text)
		}
	}
}

func codeIn(t *testing.T, p page) string {
	t.Helper()
	m := regexp.MustCompile(`2rem;">([A-Z0-9]{5})<`).FindStringSubmatch(p.body)
	if m == nil {
		t.Fatalf("no code in %s", p.body)
	}
	return m[1]
}

func TestWholeGame(t *testing.T) {
	ts, _ := site(t, nil)
	host, guest := newBrowser(t, ts.URL), newBrowser(t, ts.URL)

	host.get("/").want(t, 200, "/", "Host a Game", "Join a Game")
	host.get("/host_login").want(t, 200, "/host_login", "Welcome Host!")
	host.post("/create_session", "player_name", "  ").want(t, 400, "/create_session")
	lobby := host.post("/create_session", "player_name", "Ann", "clothing_count", "3")
	lobby.want(t, 200, "/lobby", "Ann", "3 clothing", "Start Game", "End Session")
	lobby.lacks(t, `http-equiv="refresh"`)
	code := codeIn(t, lobby)

	guest.get("/join/"+strings.ToLower(code)).want(t, 200, "/join/"+strings.ToLower(code), `value="`+code+`"`)
	guest.get("/join/NOPE").want(t, 404, "/join/NOPE")
	guest.post("/join_game", "session_code", "NOPE", "player_name", "Bob").want(t, 404, "/join_game")
	guest.post("/join_game", "session_code", code, "player_name", " ").want(t, 400, "/join_game")
	guest.post("/join_game", "session_code", code, "player_name", "Ann").want(t, 400, "/join_game", "Name already taken")
	waiting := guest.post("/join_game", "session_code", " "+strings.ToLower(code)+" ", "player_name", "<b>Bob</b>", "clothing_count", "x")
	waiting.want(t, 200, "/lobby", "&lt;b&gt;Bob&lt;/b&gt;", "0 clothing", "Leave Lobby", `http-equiv="refresh" content="3"`)
	waiting.lacks(t, "Start Game", "<b>Bob</b>")

	guest.post("/start_game").want(t, 200, "/lobby")
	turn := host.post("/start_game")
	turn.want(t, 200, "/main", "Your Turn!", "A &lt;kiss&gt;.", "Level Up", "Group Lvl 1", `Never show "kiss"`)
	turn.lacks(t, `http-equiv="refresh"`)
	watching := guest.get("/lobby")
	watching.want(t, 200, "/main", "Ann's Turn", `http-equiv="refresh" content="4"`)
	watching.lacks(t, "Level Up", "Complete")

	// The picture's address has to work as the page gives it.
	m := regexp.MustCompile(`url\('([^']+)'\)`).FindStringSubmatch(turn.body)
	if m == nil {
		t.Fatalf("no picture in %s", turn.body)
	}
	src := strings.NewReplacer("&#39;", "'", "&amp;", "&").Replace(m[1])
	if p := host.get(src); p.status != 200 || p.body != "picture" {
		t.Errorf("%s: %d %q", src, p.status, p.body)
	}

	newBrowser(t, ts.URL).post("/join_game", "session_code", code, "player_name", "Cat").want(t, 403, "/join_game")
	guest.post("/next_action", "decision", "complete").want(t, 200, "/main", "Ann's Turn")
	host.post("/next_action", "decision", "skip").want(t, 200, "/main", "Your Turn!")
	host.post("/next_action", "decision", "complete").want(t, 200, "/main", "Bob&lt;/b&gt;'s Turn")
	guest.post("/next_action", "decision", "complete").want(t, 200, "/main", "Ann's Turn", "Group Lvl 2")
	guest.post("/level_up").want(t, 200, "/main", "Group Lvl 2")
	host.post("/level_up").want(t, 200, "/main", "Group Lvl 3")
	host.post("/category_skip").want(t, 200, "/main", "Finish")
	host.post("/reset").want(t, 200, "/main", "Group Lvl 1", "kiss")

	guest.post("/end_game").want(t, 200, "/")
	host.get("/main").want(t, 200, "/main")
	host.post("/end_game").want(t, 200, "/")
	host.get("/main").want(t, 200, "/")
}

func TestLeaving(t *testing.T) {
	ts, _ := site(t, nil)
	host, guest := newBrowser(t, ts.URL), newBrowser(t, ts.URL)
	code := codeIn(t, host.post("/create_session", "player_name", "Ann"))
	guest.post("/join_game", "session_code", code, "player_name", "Bob").want(t, 200, "/lobby")
	host.post("/start_game").want(t, 200, "/main")
	host.post("/leave_game").want(t, 200, "/")
	guest.get("/main").want(t, 200, "/main", "Your Turn!")
	guest.post("/leave_game").want(t, 200, "/")
	guest.get("/join/"+code).want(t, 404, "/join/"+code)
}

func TestGuestCannotTakeOverByHosting(t *testing.T) {
	ts, _ := site(t, nil)
	host, guest := newBrowser(t, ts.URL), newBrowser(t, ts.URL)
	code := codeIn(t, host.post("/create_session", "player_name", "Ann"))
	guest.post("/join_game", "session_code", code, "player_name", "Bob").want(t, 200, "/lobby")
	if own := codeIn(t, guest.post("/create_session", "player_name", "Bob")); own == code {
		t.Error("the guest became host of the game they were in")
	}
	if again := codeIn(t, host.post("/create_session", "player_name", "Ann")); again != code {
		t.Error("the host lost their running game")
	}
}

func TestOtherSitesCannotPressButtons(t *testing.T) {
	ts, _ := site(t, nil)
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/end_game", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if p := newBrowser(t, ts.URL); p.read(p.c.Do(r)).status != 403 {
		t.Error("a request from another site was accepted")
	}
}

func TestStaticFiles(t *testing.T) {
	ts, _ := site(t, nil)
	b := newBrowser(t, ts.URL)
	for name, kind := range map[string]string{
		"css/style.css": "text/css; charset=utf-8", "js/timer.js": "text/javascript; charset=utf-8", "sounds/beep.mp3": "audio/mpeg",
	} {
		r, err := b.c.Get(ts.URL + "/static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != 200 || r.Header.Get("Content-Type") != kind {
			t.Errorf("%s: %d %s", name, r.StatusCode, r.Header.Get("Content-Type"))
		}
		again, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/static/"+name, nil)
		if err != nil {
			t.Fatal(err)
		}
		again.Header.Set("If-None-Match", r.Header.Get("ETag"))
		if p := b.read(b.c.Do(again)); p.status != http.StatusNotModified {
			t.Errorf("%s was sent again: %d", name, p.status)
		}
	}
	b.get("/static/").want(t, 404, "/static/")
	b.get("/healthz").want(t, 200, "/healthz", "ok")
	b.get(auth.CallbackPath).want(t, 404, auth.CallbackPath)
}

// provider is a login provider that says yes to everyone, unless told to misbehave.
type provider struct {
	*httptest.Server
	t       *testing.T
	key     *rsa.PrivateKey
	asked   url.Values // the last login page request
	nonce   string     // sent instead of the right one
	expired bool
	refuse  bool
	noName  bool
}

func newProvider(t *testing.T) *provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &provider{t: t, key: key}
	send := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		send(w, map[string]any{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token",
			"jwks_uri": p.URL + "/keys", "userinfo_endpoint": p.URL + "/me", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		send(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/me", func(w http.ResponseWriter, _ *http.Request) {
		send(w, map[string]any{"sub": "1", "preferred_username": "from-userinfo"})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		p.asked = r.URL.Query()
		back := url.Values{"state": {p.asked.Get("state")}, "code": {"the-code"}}
		if p.refuse {
			back = url.Values{"state": {p.asked.Get("state")}, "error": {"access_denied"}}
		}
		http.Redirect(w, r, p.asked.Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if r.FormValue("code") != "the-code" || r.FormValue("client_secret") != "shh" ||
			r.FormValue("redirect_uri") != p.asked.Get("redirect_uri") ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != p.asked.Get("code_challenge") {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		send(w, map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": p.token()})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func (p *provider) token() string {
	nonce, expires := p.asked.Get("nonce"), time.Now().Add(time.Hour)
	if p.nonce != "" {
		nonce = p.nonce
	}
	if p.expired {
		expires = time.Now().Add(-time.Hour)
	}
	claims := map[string]any{
		"iss": p.URL, "sub": "1", "aud": "me", "nonce": nonce, "iat": time.Now().Unix(), "exp": expires.Unix(),
	}
	if !p.noName {
		claims["preferred_username"] = "ann"
	}
	body, err := json.Marshal(claims)
	if err != nil {
		p.t.Error(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: p.key, KeyID: "k"}}, nil)
	if err != nil {
		p.t.Error(err)
		return ""
	}
	signed, err := signer.Sign(body)
	if err != nil {
		p.t.Error(err)
		return ""
	}
	raw, err := signed.CompactSerialize()
	if err != nil {
		p.t.Error(err)
	}
	return raw
}

func (p *provider) login() *config.OIDC {
	return &config.OIDC{Enabled: true, ClientID: "me", ClientSecret: "shh", IssuerURL: p.URL}
}

func TestLogin(t *testing.T) {
	p := newProvider(t)
	ts, _ := site(t, p.login())
	b := newBrowser(t, ts.URL)
	b.get("/host_login").want(t, 200, "/host_login", "Welcome Host!", `value="ann"`)
	if got, want := p.asked.Get("redirect_uri"), ts.URL+"/oidc/callback"; got != want {
		t.Errorf("callback %q, want %q", got, want)
	}
	b.post("/create_session", "player_name", "Ann").want(t, 200, "/lobby")
	b.get("/logout").want(t, 200, "/")
	p.noName = true
	b.get("/host_login").want(t, 200, "/host_login", `value="from-userinfo"`)
}

func TestLoginRefused(t *testing.T) {
	for name, spoil := range map[string]func(*provider){
		"wrong nonce":        func(p *provider) { p.nonce = "other" },
		"expired token":      func(p *provider) { p.expired = true },
		"provider says no":   func(p *provider) { p.refuse = true },
		"someone else's key": func(p *provider) { p.key, _ = rsa.GenerateKey(rand.Reader, 2048) },
	} {
		t.Run(name, func(t *testing.T) {
			p := newProvider(t)
			spoil(p)
			ts, _ := site(t, p.login())
			newBrowser(t, ts.URL).get("/host_login").want(t, 401, "/oidc/callback", "Login failed")
		})
	}
}

func TestLoginStateMustMatch(t *testing.T) {
	p := newProvider(t)
	ts, _ := site(t, p.login())
	b := newBrowser(t, ts.URL)
	b.get("/oidc/callback?code=the-code&state=x").want(t, 401, "/oidc/callback")
	b.c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	b.get("/host_login")
	b.get("/oidc/callback?code=the-code&state=x").want(t, 401, "/oidc/callback")
}

func TestHostingNeedsAFreshLogin(t *testing.T) {
	p := newProvider(t)
	ts, s := site(t, p.login())
	b := newBrowser(t, ts.URL)
	b.c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	sent := func(cookie *http.Cookie) string {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/create_session", strings.NewReader("player_name=Ann"))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		resp, err := b.c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.Header.Get("Location")
	}
	cookie := func(signer *auth.Signer, at time.Time) *http.Cookie {
		w := httptest.NewRecorder()
		if err := signer.Set(w, sessionCookie, session{LoggedIn: at.Unix()}, time.Hour); err != nil {
			t.Fatal(err)
		}
		return w.Result().Cookies()[0]
	}
	if got := sent(nil); got != "/host_login" {
		t.Errorf("without a login: sent to %q", got)
	}
	if got := sent(cookie(s.Signer, time.Now())); got != "/lobby" {
		t.Errorf("with a login: sent to %q", got)
	}
	if got := sent(cookie(s.Signer, time.Now().Add(-13*time.Hour))); got != "/host_login" {
		t.Errorf("with an old login: sent to %q", got)
	}
	if got := sent(cookie(auth.NewSigner("forged", false), time.Now())); got != "/host_login" {
		t.Errorf("with a forged cookie: sent to %q", got)
	}
}
