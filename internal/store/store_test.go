package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/voidgrid/datenight/internal/game"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "games.db")
	s := open(t, path)
	code, err := s.Create(t.Context(), "Ann", 3)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[A-Z0-9]{5}$`).MatchString(code) {
		t.Errorf("code %q", code)
	}
	if err := s.Update(t.Context(), code, func(g *game.Game) error { return g.Join("Bob", 2) }); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = open(t, path)
	if err := s.View(code, func(g *game.Game) error {
		if len(g.Players) != 2 || g.ClothingCounts["Bob"] != 2 {
			t.Errorf("loaded %+v", g)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(t.Context(), code); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s = open(t, path)
	defer func() { _ = s.Close() }()
	if err := s.View(code, func(*game.Game) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Errorf("a deleted game came back: %v", err)
	}
}

func TestLoadPrunesAndSkipsBroken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "games.db")
	s := open(t, path)
	data, err := os.ReadFile("../game/testdata/python-playing.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for _, row := range []struct {
		code, data string
		at         int64
	}{{"FRESH", string(data), now - 3600}, {"STALE", string(data), now - 25*3600}, {"BROKE", "{", now}} {
		if _, err := s.db.Exec("INSERT INTO games VALUES (?, ?, ?)", row.code, row.data, row.at); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	s = open(t, path)
	defer func() { _ = s.Close() }()
	if len(s.games) != 1 || s.games["FRESH"] == nil {
		t.Errorf("loaded %v, want only FRESH", s.games)
	}
}

func TestLastPlayerLeavingDeletes(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "games.db"))
	defer func() { _ = s.Close() }()
	code, err := s.Create(t.Context(), "Ann", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(t.Context(), code, func(g *game.Game) error { g.Players = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if len(s.games) != 0 {
		t.Error("the empty game was kept")
	}
}

func TestManyAtOnce(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "games.db"))
	defer func() { _ = s.Close() }()
	code, err := s.Create(t.Context(), "Ann", 0)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			if err := s.Update(t.Context(), code, func(g *game.Game) error { return g.Join(fmt.Sprint("p", i), i) }); err != nil {
				t.Error(err)
			}
			if _, err := s.Create(t.Context(), "other", 0); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := len(s.games[code].Players); n != 41 {
		t.Errorf("%d players, want 41", n)
	}
	if len(s.games) != 41 {
		t.Errorf("%d games, want 41", len(s.games))
	}
}
