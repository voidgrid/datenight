package game

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/voidgrid/datenight/internal/config"
)

type noMedia struct{}

func (noMedia) Pick(string, int, Rand) (string, bool, bool) { return "", false, false }

func num(n int) *int { return &n }

func rules(actions map[string]config.Action) *Rules {
	return &Rules{
		Actions: actions, Media: noMedia{},
		Rand:        rand.New(rand.NewPCG(1, 2)), //nolint:gosec // G404: a fixed seed keeps the tests the same
		Progression: config.Progression{NewLevelMultiplier: 3, ActionsPerLevelPerPlayer: 2},
	}
}

func hug() map[string]config.Action {
	return map[string]config.Action{"hug": {Description: "A hug.", Weight: 1, Level: 1}}
}

func started(t *testing.T, r *Rules, players ...string) *Game {
	t.Helper()
	g := New("AAAAA", players[0], 2)
	for _, p := range players[1:] {
		if err := g.Join(p, 2); err != nil {
			t.Fatal(err)
		}
	}
	r.Start(g)
	return g
}

// drawn counts what the current player gets over many draws.
func drawn(r *Rules, g *Game, n int) map[string]int {
	got := map[string]int{}
	for range n {
		r.Skip(g)
		got[string(g.CurrentAction)]++
	}
	return got
}

func TestJoin(t *testing.T) {
	r := rules(hug())
	g := New("AAAAA", "Ann", 1)
	if err := g.Join("Ann", 1); !errors.Is(err, ErrNameTaken) {
		t.Errorf("same name: %v", err)
	}
	if err := g.Join("Bob", 1); err != nil {
		t.Error(err)
	}
	r.Start(g)
	if err := g.Join("Cat", 1); !errors.Is(err, ErrStarted) {
		t.Errorf("after the start: %v", err)
	}
}

func TestCompletePassesTheTurnAndSkipKeepsIt(t *testing.T) {
	r := rules(hug())
	g := started(t, r, "Ann", "Bob", "Cat")
	r.Skip(g)
	if g.CurrentActor != "Ann" || len(g.GlobalCompletions) != 0 {
		t.Errorf("after a skip: %+v", g)
	}
	target := string(g.TargetPlayer)
	r.Complete(g)
	if g.CurrentActor != target {
		t.Errorf("turn went to %s, want %s", g.CurrentActor, target)
	}
	if g.GlobalCompletions["hug"] != 1 || g.PerTargetCompletions[target]["hug"] != 1 {
		t.Errorf("not counted: %+v", g)
	}
	if string(g.TargetPlayer) == g.CurrentActor {
		t.Error("the player is their own target")
	}
}

func TestCategorySkipIsPerPlayerUntilReset(t *testing.T) {
	r := rules(map[string]config.Action{
		"hug": {Description: "x", Weight: 1, Level: 1}, "kiss": {Description: "y", Weight: 1, Level: 1},
	})
	g := started(t, r, "Ann", "Bob")
	gone := string(g.CurrentAction)
	r.SkipCategory(g)
	if got := drawn(r, g, 200); got[gone] != 0 {
		t.Errorf("%s came back %d times", gone, got[gone])
	}
	g.CurrentActor = "Bob"
	if got := drawn(r, g, 200); got[gone] == 0 {
		t.Error("the other player lost it too")
	}
	r.Reset(g)
	if got := drawn(r, g, 200); g.CurrentActor != "Ann" || got[gone] == 0 {
		t.Error("the reset did not bring it back")
	}
}

func TestLevelNeedsEveryPlayer(t *testing.T) {
	r := rules(hug())
	g := started(t, r, "Ann", "Bob")
	for i, want := range []int{1, 1, 1, 2} {
		r.Complete(g)
		if g.Level != want {
			t.Fatalf("after %d: level %d, want %d", i+1, g.Level, want)
		}
	}
	if len(g.LevelActorProgress) != 0 {
		t.Errorf("progress was kept: %v", g.LevelActorProgress)
	}
	for range 40 {
		r.Complete(g)
	}
	if g.Level != MaxLevel {
		t.Errorf("level %d, want %d", g.Level, MaxLevel)
	}
	g.LevelUp()
	if g.Level != MaxLevel {
		t.Error("went past the last level")
	}
}

func TestLeavingDoesNotRaiseTheLevelByItself(t *testing.T) {
	r := rules(hug())
	g := started(t, r, "Ann", "Bob", "Cat")
	g.LevelActorProgress = map[string]int{"Ann": 2, "Bob": 2}
	r.Leave(g, "Cat")
	if g.Level != 1 {
		t.Fatal("the level went up when a player left")
	}
	r.Complete(g)
	if g.Level != 2 {
		t.Error("the level did not go up on the next complete")
	}
}

func TestNewestLevelIsMoreLikely(t *testing.T) {
	r := rules(map[string]config.Action{
		"one": {Description: "x", Weight: 1, Level: 1}, "two": {Description: "y", Weight: 1, Level: 2},
	})
	g := started(t, r, "Ann", "Bob")
	if got := drawn(r, g, 200); got["two"] != 0 {
		t.Error("an action came before its level")
	}
	if w := r.weight(g, "one", "Bob"); w != 1 {
		t.Errorf("level 1 weight %d, want 1", w)
	}
	g.LevelUp()
	if one, two := r.weight(g, "one", "Bob"), r.weight(g, "two", "Bob"); one != 1 || two != 3 {
		t.Errorf("weights %d and %d, want 1 and 3", one, two)
	}
	if got := drawn(r, g, 4000); got["two"] < 2800 || got["two"] > 3200 {
		t.Errorf("drawn %v, want about 3 in 4 to be two", got)
	}
}

func TestCaps(t *testing.T) {
	r := rules(map[string]config.Action{
		"all":    {Description: "x", Weight: 1, Level: 1, MaxUses: num(2)},
		"each":   {Description: "x", Weight: 1, Level: 1, MaxUsesPerTarget: num(1)},
		"remove": {Description: "x", Weight: 1, Level: 1, PerClothing: true},
	})
	g := started(t, r, "Ann", "Bob", "Cat")
	g.GlobalCompletions["all"] = 2
	g.PerTargetCompletions["Bob"] = map[string]int{"each": 1, "remove": 1}
	g.ClothingCounts = map[string]int{"Ann": 1, "Bob": 2, "Cat": 0}
	for _, c := range []struct {
		action, target string
		want           int
	}{
		{"all", "Bob", 0},
		{"all", "Cat", 0},
		{"each", "Bob", 0},
		{"each", "Cat", 1},
		{"remove", "Bob", 1},
		{"remove", "Cat", 0},
	} {
		if got := r.weight(g, c.action, c.target); got != c.want {
			t.Errorf("%s on %s: weight %d, want %d", c.action, c.target, got, c.want)
		}
	}
	g.PerTargetCompletions["Bob"]["remove"] = 2
	if r.weight(g, "remove", "Bob") != 0 {
		t.Error("removed more than they were wearing")
	}
}

func TestNothingLeftIsFinish(t *testing.T) {
	r := rules(hug())
	g := started(t, r, "Ann", "Bob")
	r.SkipCategory(g)
	if g.CurrentAction != finish || g.MediaURL != "" || !strings.Contains(g.Description, "completed") {
		t.Errorf("got %+v", g)
	}
}

func TestLeave(t *testing.T) {
	r := rules(hug())
	g := started(t, r, "Ann", "Bob", "Cat")
	if !r.Leave(g, "Ann") || g.CurrentActor == "Ann" || g.TargetPlayer == "Ann" {
		t.Errorf("after the current player left: %+v", g)
	}
	if _, ok := g.ClothingCounts["Ann"]; ok {
		t.Error("the clothing count was kept")
	}
	left := string(g.TargetPlayer)
	actor := g.CurrentActor
	if !r.Leave(g, left) || g.CurrentActor != actor || string(g.TargetPlayer) != actor {
		t.Errorf("after the target left: %+v", g)
	}
	if r.Leave(g, actor) {
		t.Error("an empty game was kept")
	}
}

func TestResetKeepsClothing(t *testing.T) {
	r := rules(hug())
	g := started(t, r, "Ann", "Bob")
	r.Complete(g)
	g.LevelUp()
	r.Reset(g)
	if g.Level != 1 || len(g.GlobalCompletions)+len(g.PerTargetCompletions) != 0 || g.CurrentActor != "Ann" {
		t.Errorf("not reset: %+v", g)
	}
	if g.ClothingCounts["Bob"] != 2 {
		t.Error("the clothing counts were lost")
	}
}

// Games written by the Python version must load, and come back out with every field the same.
func TestPythonGames(t *testing.T) {
	for _, name := range []string{"python-lobby.json", "python-playing.json"} {
		data, err := os.ReadFile("testdata/" + name) //nolint:gosec // G304: one of the two names above
		if err != nil {
			t.Fatal(err)
		}
		g, err := Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out, err := json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		var before, after map[string]any
		if err := errors.Join(json.Unmarshal(data, &before), json.Unmarshal(out, &after)); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, after) {
			t.Errorf("%s changed:\n%v\n%v", name, before, after)
		}
	}
}

func TestOldGameWithoutNewerFields(t *testing.T) {
	g, err := Parse([]byte(`{"code":"AAAAA","host":"Ann","status":"playing","players":["Ann","Bob"],"level":1,
		"current_actor":"Ann","current_action":"hug","target_player":"Bob","media_url":null}`))
	if err != nil {
		t.Fatal(err)
	}
	r := rules(hug())
	r.Complete(g)
	r.SkipCategory(g)
	if _, err := Parse([]byte(`{}`)); err == nil {
		t.Error("an empty object is not a game")
	}
}
