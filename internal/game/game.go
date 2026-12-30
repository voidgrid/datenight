// Package game holds the rules: whose turn it is, what they get, and when the level goes up. It knows
// nothing of HTTP or the database.
package game

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/voidgrid/datenight/internal/config"
)

// MaxLevel is the last level.
const MaxLevel = 4

// Status values of a game.
const (
	Lobby   = "lobby"
	Playing = "playing"
)

// finish is the action shown when nothing is left to draw.
const finish = "Finish"

// Why a player could not join.
var (
	ErrStarted   = errors.New("game already in progress")
	ErrNameTaken = errors.New("name already taken")
)

// Text is a string stored as null when empty, as the Python version did.
type Text string

// MarshalJSON writes null for an empty text. Reading null already gives an empty one.
func (t Text) MarshalJSON() ([]byte, error) {
	if t == "" {
		return []byte("null"), nil
	}
	return json.Marshal(string(t))
}

// Game is one session. Its JSON is what the database holds, with the same keys as the Python version.
type Game struct {
	Code                 string                    `json:"code"`
	Host                 string                    `json:"host"`
	Status               string                    `json:"status"`
	Players              []string                  `json:"players"`
	ClothingCounts       map[string]int            `json:"clothing_counts"`
	Level                int                       `json:"level"`
	LevelActorProgress   map[string]int            `json:"level_actor_progress"`
	GlobalCompletions    map[string]int            `json:"global_completions"`
	PerTargetCompletions map[string]map[string]int `json:"per_target_completions"`
	CategorySkips        map[string][]string       `json:"category_skips"`
	CurrentActor         string                    `json:"current_actor"`
	CurrentAction        Text                      `json:"current_action"`
	TargetPlayer         Text                      `json:"target_player"`
	Description          string                    `json:"description"`
	MediaURL             Text                      `json:"media_url"`
	MediaType            string                    `json:"media_type"`
}

// New returns a game in the lobby with only its host.
func New(code, host string, clothing int) *Game {
	g := &Game{
		Code: code, Host: host, Status: Lobby, Players: []string{host}, CurrentActor: host,
		ClothingCounts: map[string]int{host: clothing}, MediaType: "image",
	}
	g.clear()
	return g
}

// Parse reads a saved game. Fields added since it was saved get their empty value.
func Parse(data []byte) (*Game, error) {
	g := &Game{}
	if err := json.Unmarshal(data, g); err != nil {
		return nil, err
	}
	if g.Code == "" || len(g.Players) == 0 {
		return nil, errors.New("not a game")
	}
	if g.ClothingCounts == nil {
		g.ClothingCounts = map[string]int{}
	}
	if g.LevelActorProgress == nil {
		g.LevelActorProgress = map[string]int{}
	}
	if g.GlobalCompletions == nil {
		g.GlobalCompletions = map[string]int{}
	}
	if g.PerTargetCompletions == nil {
		g.PerTargetCompletions = map[string]map[string]int{}
	}
	if g.CategorySkips == nil {
		g.CategorySkips = map[string][]string{}
	}
	return g, nil
}

// clear puts progress back to the start.
func (g *Game) clear() {
	g.Level = 1
	g.LevelActorProgress = map[string]int{}
	g.GlobalCompletions = map[string]int{}
	g.PerTargetCompletions = map[string]map[string]int{}
	g.CategorySkips = map[string][]string{}
}

// Join adds a player to a game that has not started.
func (g *Game) Join(name string, clothing int) error {
	if g.Status != Lobby {
		return ErrStarted
	}
	if slices.Contains(g.Players, name) {
		return ErrNameTaken
	}
	g.Players = append(g.Players, name)
	g.ClothingCounts[name] = clothing
	return nil
}

// LevelUp is the host's button: it skips ahead one level.
func (g *Game) LevelUp() {
	if g.Level < MaxLevel {
		g.Level++
		g.LevelActorProgress = map[string]int{}
	}
}

// Rand picks a number from 0 up to but not including n.
type Rand interface{ IntN(n int) int }

// Media finds a picture or video for an action at a level or below.
type Media interface {
	Pick(action string, level int, r Rand) (path string, video, ok bool)
}

// Rules are the settings every game is played by.
type Rules struct {
	Actions     map[string]config.Action
	Progression config.Progression
	Media       Media
	Rand        Rand
}

// Start leaves the lobby and draws the first action.
func (r *Rules) Start(g *Game) {
	g.Status = Playing
	r.draw(g)
}

// Skip gives the same player another action.
func (r *Rules) Skip(g *Game) { r.draw(g) }

// SkipCategory gives the same player another action, and never this one again.
func (r *Rules) SkipCategory(g *Game) {
	action := string(g.CurrentAction)
	if action != "" && !slices.Contains(g.CategorySkips[g.CurrentActor], action) {
		g.CategorySkips[g.CurrentActor] = append(g.CategorySkips[g.CurrentActor], action)
	}
	r.draw(g)
}

// Complete counts the action, raises the level once every player has done enough, and passes the turn
// to the target.
func (r *Rules) Complete(g *Game) {
	action, target := string(g.CurrentAction), string(g.TargetPlayer)
	g.GlobalCompletions[action]++
	if g.PerTargetCompletions[target] == nil {
		g.PerTargetCompletions[target] = map[string]int{}
	}
	g.PerTargetCompletions[target][action]++

	if g.Level < MaxLevel {
		g.LevelActorProgress[g.CurrentActor]++
		if !slices.ContainsFunc(g.Players, func(p string) bool {
			return g.LevelActorProgress[p] < r.Progression.ActionsPerLevelPerPlayer
		}) {
			g.LevelUp()
		}
	}

	if slices.Contains(g.Players, target) {
		g.CurrentActor = target
	} else {
		g.CurrentActor = pick(r.Rand, g.Players)
	}
	r.draw(g)
}

// Leave removes a player and reports whether anyone is left. The turn moves on if they were part of it.
func (r *Rules) Leave(g *Game, name string) bool {
	g.Players = slices.DeleteFunc(g.Players, func(p string) bool { return p == name })
	delete(g.ClothingCounts, name)
	delete(g.LevelActorProgress, name)
	if len(g.Players) == 0 {
		return false
	}
	switch name {
	case g.CurrentActor:
		g.CurrentActor = pick(r.Rand, g.Players)
		r.draw(g)
	case string(g.TargetPlayer):
		r.draw(g)
	}
	return true
}

// Reset starts over with the same players. They are still wearing what they said.
func (r *Rules) Reset(g *Game) {
	g.clear()
	g.CurrentActor = g.Players[0]
	r.draw(g)
}

// draw picks a target, an action and a picture for the current player.
func (r *Rules) draw(g *Game) {
	target := g.CurrentActor
	others := slices.DeleteFunc(slices.Clone(g.Players), func(p string) bool { return p == g.CurrentActor })
	if len(others) > 0 {
		target = pick(r.Rand, others)
	}
	g.TargetPlayer = Text(target)

	names := slices.Sorted(maps.Keys(r.Actions))
	weights, total := make([]int, len(names)), 0
	for i, name := range names {
		weights[i] = r.weight(g, name, target)
		total += weights[i]
	}
	g.MediaURL = ""
	if total == 0 {
		g.CurrentAction = finish
		g.Description = "The group has completed all available levels!"
		return
	}
	at, i := r.Rand.IntN(total), 0
	for at >= weights[i] {
		at -= weights[i]
		i++
	}
	g.CurrentAction = Text(names[i])
	g.Description = r.Actions[names[i]].Description
	if path, video, ok := r.Media.Pick(names[i], g.Level, r.Rand); ok {
		g.MediaURL, g.MediaType = Text(path), "image"
		if video {
			g.MediaType = "video"
		}
	}
}

// weight is how likely an action is for the current player and this target; 0 is not at all.
func (r *Rules) weight(g *Game, name, target string) int {
	a := r.Actions[name]
	perTarget := g.PerTargetCompletions[target][name]
	switch {
	case a.Level > g.Level,
		a.MaxUses != nil && g.GlobalCompletions[name] >= *a.MaxUses,
		a.MaxUsesPerTarget != nil && perTarget >= *a.MaxUsesPerTarget,
		a.PerClothing && perTarget >= g.ClothingCounts[target],
		slices.Contains(g.CategorySkips[g.CurrentActor], name):
		return 0
	}
	if a.Level == g.Level && g.Level > 1 {
		return a.Weight * r.Progression.NewLevelMultiplier
	}
	return a.Weight
}

func pick(r Rand, from []string) string { return from[r.IntN(len(from))] }
