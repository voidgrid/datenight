// Package store keeps the games in memory and mirrors each change to SQLite, so they survive a restart.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite" // the database driver

	"github.com/voidgrid/datenight/internal/game"
)

// stale is how long an untouched game is kept. They are deleted at startup.
const stale = 24 * time.Hour

const (
	codeLetters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	codeLength  = 5
)

// ErrNotFound means no game has that code.
var ErrNotFound = errors.New("no such game")

// Store holds every running game. One lock covers all of them, saving included.
type Store struct {
	mu    sync.Mutex
	games map[string]*game.Game
	db    *sql.DB
}

// Open loads the games saved at path, creating the file if needed.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{games: map[string]*game.Game{}, db: db}
	if err := s.load(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return s, nil
}

func (s *Store) load(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS games (
		code TEXT PRIMARY KEY,
		data TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	)`); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM games WHERE updated_at < ?", time.Now().Add(-stale).Unix()); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT code, data FROM games")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var code, data string
		if err := rows.Scan(&code, &data); err != nil {
			return err
		}
		g, err := game.Parse([]byte(data))
		if err != nil {
			slog.Warn("skipping a saved game that cannot be read", "code", code, "err", err)
			continue
		}
		s.games[code] = g
	}
	return rows.Err()
}

// Close closes the database.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Close()
}

// Create starts a game in the lobby and returns its code, which no other game has.
func (s *Store) Create(ctx context.Context, host string, clothing int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	code, err := newCode()
	for err == nil && s.games[code] != nil {
		code, err = newCode()
	}
	if err != nil {
		return "", err
	}
	g := game.New(code, host, clothing)
	if err := s.save(ctx, g); err != nil {
		return "", err
	}
	s.games[code] = g
	return code, nil
}

// View calls fn with a game, which it must neither change nor keep.
func (s *Store) View(code string, fn func(*game.Game) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.games[code]
	if g == nil {
		return ErrNotFound
	}
	return fn(g)
}

// Update calls fn with a game to change, then saves it. An error from fn saves nothing, so fn must
// return one only before it changes anything.
func (s *Store) Update(ctx context.Context, code string, fn func(*game.Game) error) error {
	return s.View(code, func(g *game.Game) error {
		if err := fn(g); err != nil {
			return err
		}
		if len(g.Players) == 0 {
			return s.remove(ctx, code)
		}
		return s.save(ctx, g)
	})
}

// Delete ends a game.
func (s *Store) Delete(ctx context.Context, code string) error {
	return s.View(code, func(*game.Game) error { return s.remove(ctx, code) })
}

func (s *Store) remove(ctx context.Context, code string) error {
	delete(s.games, code)
	_, err := s.db.ExecContext(context.WithoutCancel(ctx), "DELETE FROM games WHERE code = ?", code)
	return err
}

func (s *Store) save(ctx context.Context, g *game.Game) error {
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	// A browser that goes away must not leave the file behind the game in memory.
	_, err = s.db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO games (code, data, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(code) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at`,
		g.Code, string(data), time.Now().Unix())
	return err
}

func newCode() (string, error) {
	code := make([]byte, codeLength)
	for i := range code {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(codeLetters))))
		if err != nil {
			return "", err
		}
		code[i] = codeLetters[n.Int64()]
	}
	return string(code), nil
}
