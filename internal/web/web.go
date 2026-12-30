// Package web serves the pages.
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/voidgrid/datenight/internal/auth"
	"github.com/voidgrid/datenight/internal/game"
	"github.com/voidgrid/datenight/internal/store"
	"github.com/voidgrid/datenight/web"
)

const (
	sessionCookie = "datenight"
	sessionLife   = 31 * 24 * time.Hour
	// loginLife is how long after logging in someone can still host a new game.
	loginLife = 12 * time.Hour
	maxForm   = 64 << 10
	maxName   = 100 // characters; the name has to fit in the cookie
)

// session is what the browser remembers.
type session struct {
	Name     string `json:"n,omitempty"`
	Code     string `json:"c,omitempty"`
	Host     bool   `json:"h,omitempty"`
	LoggedIn int64  `json:"l,omitempty"` // when they logged in, in Unix seconds
	Username string `json:"u,omitempty"` // their name at the login provider
}

// Server has what the pages need. OIDC is nil when no login is needed to host.
type Server struct {
	Store  *store.Store
	Rules  *game.Rules
	Signer *auth.Signer
	OIDC   *auth.OIDC
	Images http.Handler

	pages *template.Template
}

// Handler returns the whole site.
func (s *Server) Handler() (http.Handler, error) {
	var err error
	if s.pages, err = template.ParseFS(web.Files, "templates/*.html"); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /join/{code}", s.joinLink)
	mux.HandleFunc("GET /host_login", s.hostLogin)
	mux.HandleFunc("GET "+auth.CallbackPath, s.callback)
	mux.HandleFunc("GET /logout", s.logout)
	mux.HandleFunc("GET /lobby", s.lobby)
	mux.HandleFunc("GET /main", s.main)
	mux.HandleFunc("POST /create_session", s.createSession)
	mux.HandleFunc("POST /join_game", s.joinGame)
	mux.HandleFunc("POST /start_game", s.asHost(s.Rules.Start))
	mux.HandleFunc("POST /level_up", s.asHost((*game.Game).LevelUp))
	mux.HandleFunc("POST /reset", s.asHost(s.Rules.Reset))
	mux.HandleFunc("POST /next_action", s.nextAction)
	mux.HandleFunc("POST /category_skip", s.asActor(s.Rules.SkipCategory))
	mux.HandleFunc("POST /leave_game", s.leave)
	mux.HandleFunc("POST /end_game", s.end)
	mux.Handle("GET /static/images/{file...}", s.Images)
	if err := addStatic(mux); err != nil {
		return nil, err
	}
	return headers(http.NewCrossOriginProtection().Handler(mux)), nil
}

// headers has browsers check for a newer version of everything, as pages change with each turn.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		next.ServeHTTP(w, r)
	})
}

// addStatic serves the built-in files. They carry no dates, so an ETag saves sending them again on
// every page refresh.
func addStatic(mux *http.ServeMux) error {
	return fs.WalkDir(web.Files, "static", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := web.Files.ReadFile(name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		tag := `"` + hex.EncodeToString(sum[:8]) + `"`
		mux.HandleFunc("GET /"+name, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", tag)
			http.ServeContent(w, r, path.Base(name), time.Time{}, bytes.NewReader(data))
		})
		return nil
	})
}

func (s *Server) session(r *http.Request) session {
	var v session
	if !s.Signer.Get(r, sessionCookie, &v) {
		return session{}
	}
	return v
}

func (s *Server) remember(w http.ResponseWriter, v session) bool {
	if err := s.Signer.Set(w, sessionCookie, v, sessionLife); err != nil {
		broken(w, err)
		return false
	}
	return true
}

func broken(w http.ResponseWriter, err error) {
	slog.Error("request failed", "err", err)
	http.Error(w, "Something went wrong.", http.StatusInternalServerError)
}

func to(w http.ResponseWriter, r *http.Request, where string) {
	http.Redirect(w, r, where, http.StatusSeeOther)
}

// show renders in full before sending, so a slow browser cannot hold up a game's lock.
func (s *Server) show(w http.ResponseWriter, page string, data any) {
	var b bytes.Buffer
	if err := s.pages.ExecuteTemplate(&b, page, data); err != nil {
		broken(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = b.WriteTo(w)
}

func (s *Server) index(w http.ResponseWriter, _ *http.Request) {
	s.show(w, "index.html", struct{ Code string }{})
}

func (s *Server) joinLink(w http.ResponseWriter, r *http.Request) {
	code := strings.ToUpper(r.PathValue("code"))
	if s.Store.View(code, func(*game.Game) error { return nil }) != nil {
		http.Error(w, "Invalid or expired session code. Go back and try again.", http.StatusNotFound)
		return
	}
	s.show(w, "index.html", struct{ Code string }{code})
}

// mayHost reports whether this browser can start a new game.
func (s *Server) mayHost(v session) bool {
	return s.OIDC == nil || time.Since(time.Unix(v.LoggedIn, 0)) < loginLife
}

func (s *Server) hostLogin(w http.ResponseWriter, r *http.Request) {
	v := s.session(r)
	if s.mayHost(v) {
		s.show(w, "host_setup.html", struct{ Name string }{v.Username})
		return
	}
	where, err := s.OIDC.Begin(w, r)
	if err != nil {
		slog.Warn("login", "err", err)
		http.Error(w, "The login provider cannot be reached. Try again later.", http.StatusBadGateway)
		return
	}
	to(w, r, where)
}

func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	if s.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	name, err := s.OIDC.Finish(w, r)
	if err != nil {
		slog.Warn("login", "err", err)
		http.Error(w, "Login failed. Go back to the start page and try again.", http.StatusUnauthorized)
		return
	}
	v := s.session(r)
	v.LoggedIn, v.Username = time.Now().Unix(), clip(name)
	if s.remember(w, v) {
		to(w, r, "/host_login")
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.Signer.Clear(w, sessionCookie)
	to(w, r, "/")
}

func clip(name string) string {
	if runes := []rune(name); len(runes) > maxName {
		return string(runes[:maxName])
	}
	return name
}

// clothing is how many items a player says they wear. Anything else than a positive number is 0.
func clothing(r *http.Request) int {
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("clothing_count")))
	if err != nil {
		return 0
	}
	return max(0, n)
}

// playerName reads the name from a form, or answers the request if it will not do.
func playerName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := strings.TrimSpace(r.FormValue("player_name"))
	if name == "" || clip(name) != name {
		http.Error(w, "A name is required, of at most "+strconv.Itoa(maxName)+" characters.", http.StatusBadRequest)
		return "", false
	}
	return name, true
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request) {
	v := s.session(r)
	if !s.mayHost(v) {
		to(w, r, "/host_login")
		return
	}
	name, ok := playerName(w, r)
	if !ok {
		return
	}
	// A host who comes back under the same name gets their running game. Anyone else gets a new one,
	// or a guest could log in and take over the game they are in.
	if !v.Host || v.Name != name || s.Store.View(v.Code, func(*game.Game) error { return nil }) != nil {
		code, err := s.Store.Create(r.Context(), name, clothing(r))
		if err != nil {
			broken(w, err)
			return
		}
		v.Name, v.Code, v.Host = name, code, true
	}
	if s.remember(w, v) {
		to(w, r, "/lobby")
	}
}

func (s *Server) joinGame(w http.ResponseWriter, r *http.Request) {
	name, ok := playerName(w, r)
	if !ok {
		return
	}
	code := strings.ToUpper(strings.TrimSpace(r.FormValue("session_code")))
	err := s.Store.Update(r.Context(), code, func(g *game.Game) error { return g.Join(name, clothing(r)) })
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "Invalid session code.", http.StatusNotFound)
	case errors.Is(err, game.ErrStarted):
		http.Error(w, "Game already in progress.", http.StatusForbidden)
	case errors.Is(err, game.ErrNameTaken):
		http.Error(w, "Name already taken.", http.StatusBadRequest)
	case err != nil:
		broken(w, err)
	default:
		v := s.session(r)
		v.Name, v.Code, v.Host = name, code, false
		if s.remember(w, v) {
			to(w, r, "/lobby")
		}
	}
}

// player is a line in the lobby.
type player struct {
	Name     string
	Clothing int
	Declared bool
}

func (s *Server) lobby(w http.ResponseWriter, r *http.Request) {
	s.page(w, r, func(v session, g *game.Game) (page, elsewhere string, data any) {
		if g.Status == game.Playing {
			return "", "/main", nil
		}
		players := make([]player, len(g.Players))
		for i, name := range g.Players {
			n, ok := g.ClothingCounts[name]
			players[i] = player{Name: name, Clothing: n, Declared: ok}
		}
		return "lobby.html", "", struct {
			Game    *game.Game
			Players []player
			IsHost  bool
		}{g, players, v.Host}
	})
}

func (s *Server) main(w http.ResponseWriter, r *http.Request) {
	s.page(w, r, func(v session, g *game.Game) (page, elsewhere string, data any) {
		if g.Status == game.Lobby {
			return "", "/lobby", nil
		}
		media := ""
		if g.MediaURL != "" {
			media = (&url.URL{Path: "/static/" + string(g.MediaURL)}).EscapedPath()
		}
		return "main.html", "", struct {
			Game        *game.Game
			User, Media string
		}{g, v.Name, media}
	})
}

// page shows the browser's game, or sends it elsewhere.
func (s *Server) page(w http.ResponseWriter, r *http.Request,
	fn func(session, *game.Game) (page, elsewhere string, data any),
) {
	v := s.session(r)
	var b bytes.Buffer
	elsewhere := ""
	err := s.Store.View(v.Code, func(g *game.Game) error {
		var page string
		var data any
		if page, elsewhere, data = fn(v, g); elsewhere != "" {
			return nil
		}
		return s.pages.ExecuteTemplate(&b, page, data)
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		to(w, r, "/")
	case err != nil:
		broken(w, err)
	case elsewhere != "":
		to(w, r, elsewhere)
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = b.WriteTo(w)
	}
}

// errNotYours means the button was not this player's to press. They just see the game again.
var errNotYours = errors.New("not allowed")

func (s *Server) change(w http.ResponseWriter, r *http.Request, fn func(session, *game.Game) error) {
	v := s.session(r)
	err := s.Store.Update(r.Context(), v.Code, func(g *game.Game) error { return fn(v, g) })
	switch {
	case errors.Is(err, store.ErrNotFound):
		to(w, r, "/")
	case err != nil && !errors.Is(err, errNotYours):
		broken(w, err)
	default:
		to(w, r, "/main")
	}
}

// asHost is a button only the host may press.
func (s *Server) asHost(fn func(*game.Game)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.change(w, r, func(v session, g *game.Game) error {
			if !v.Host {
				return errNotYours
			}
			fn(g)
			return nil
		})
	}
}

// asActor is a button only the player whose turn it is may press.
func (s *Server) asActor(fn func(*game.Game)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.change(w, r, func(v session, g *game.Game) error {
			if g.Status != game.Playing || v.Name != g.CurrentActor {
				return errNotYours
			}
			fn(g)
			return nil
		})
	}
}

func (s *Server) nextAction(w http.ResponseWriter, r *http.Request) {
	next := s.Rules.Skip
	if r.FormValue("decision") == "complete" {
		next = s.Rules.Complete
	}
	s.asActor(next)(w, r)
}

func (s *Server) leave(w http.ResponseWriter, r *http.Request) {
	s.goodbye(w, r, func(ctx context.Context, v session) error {
		return s.Store.Update(ctx, v.Code, func(g *game.Game) error { s.Rules.Leave(g, v.Name); return nil })
	})
}

func (s *Server) end(w http.ResponseWriter, r *http.Request) {
	s.goodbye(w, r, func(ctx context.Context, v session) error {
		if !v.Host {
			return nil
		}
		return s.Store.Delete(ctx, v.Code)
	})
}

// goodbye takes the browser out of its game.
func (s *Server) goodbye(w http.ResponseWriter, r *http.Request, fn func(context.Context, session) error) {
	v := s.session(r)
	if err := fn(r.Context(), v); err != nil && !errors.Is(err, store.ErrNotFound) {
		broken(w, err)
		return
	}
	v.Code = ""
	if s.remember(w, v) {
		to(w, r, "/")
	}
}
