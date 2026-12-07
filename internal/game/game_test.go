package game

import (
	"math"
	"testing"
	"time"
)

// arena returns a game with two players a and b standing at the given spots,
// a aiming at b, spawn protection off.
func arena(t *testing.T, ax, ay, bx, by float64) (*Game, *Player, *Player) {
	t.Helper()
	g := New()
	for _, id := range []string{"a", "b"} {
		if err := g.Join(id, id, make(chan []byte, 1)); err != nil {
			t.Fatal(err)
		}
	}
	a, b := g.players["a"], g.players["b"]
	a.x, a.y, b.x, b.y = ax, ay, bx, by
	a.shieldUntil, b.shieldUntil = 0, 0
	l := math.Hypot(bx-ax, by-ay)
	a.in = Input{AX: (bx - ax) / l, AY: (by - ay) / l, Fire: true}
	return g, a, b
}

func steps(g *Game, n int) {
	for range n {
		g.step()
	}
}

func TestShootingKillsAndRespawns(t *testing.T) {
	g, a, b := arena(t, 950, 1022, 1250, 1022) // both standing on the centre mound
	var killed bool
	for range 3 * TickRate {
		g.step()
		for _, e := range g.events {
			if e.K == "kill" && e.A == "a" && e.V == "b" {
				killed = true
			}
		}
		g.events = g.events[:0]
		if killed {
			break
		}
	}
	if !killed || b.alive || a.kills != 1 || b.deaths != 1 || a.streak != 1 {
		t.Fatalf("killed=%v b.alive=%v a.kills=%d b.deaths=%d", killed, b.alive, a.kills, b.deaths)
	}
	steps(g, respawnTicks)
	if !b.alive || b.hp != maxHP {
		t.Fatalf("b did not respawn: alive=%v hp=%d", b.alive, b.hp)
	}
}

func TestWallBlocksBullets(t *testing.T) {
	g, _, b := arena(t, 560, 1082, 800, 1082) // the left boulder (640..710) is between them
	steps(g, 2*TickRate)
	if b.hp != maxHP {
		t.Fatalf("bullet went through the wall: b.hp=%d", b.hp)
	}
}

func TestPlayersCannotEnterWallsOrLeaveArena(t *testing.T) {
	g, a, b := arena(t, 580, 1082, 20, 20)
	a.in = Input{MX: 1} // walk right into the left boulder
	b.in = Input{MX: -1, MY: -1}
	steps(g, 2*TickRate)
	if a.x > 640-playerR+0.01 {
		t.Errorf("a walked into the wall: x=%.1f", a.x)
	}
	if b.x < playerR || b.y < playerR {
		t.Errorf("b left the arena: %.1f,%.1f", b.x, b.y)
	}
}

func TestSpawnShieldAndGlassMode(t *testing.T) {
	g, a, b := arena(t, 950, 1022, 1150, 1022)
	b.shieldUntil = g.tick + 10*TickRate
	steps(g, TickRate)
	if b.hp != maxHP {
		t.Fatalf("shielded player took damage: hp=%d", b.hp)
	}
	b.shieldUntil = 0
	if label, changed := g.SetMode("glass", "test"); !changed || label != "One-shot kills" {
		t.Fatalf("SetMode = %q %v", label, changed)
	}
	if _, changed := g.SetMode("glass", "test"); changed {
		t.Fatal("setting the same mode again should report no change")
	}
	steps(g, TickRate)
	if b.alive || b.deaths != 1 || a.kills != 1 {
		t.Fatalf("one hit should kill in glass mode: alive=%v deaths=%d", b.alive, b.deaths)
	}
}

func TestRoundCycle(t *testing.T) {
	g, a, _ := arena(t, 950, 1022, 1250, 1022)
	a.kills = 4
	g.roundEnd = g.tick + 1
	g.step()
	if g.breakEnd == 0 || len(g.events) == 0 || g.events[len(g.events)-1] != (Event{K: "round", A: "a", N: 4}) {
		t.Fatalf("round did not end with a as winner: breakEnd=%d events=%v", g.breakEnd, g.events)
	}
	steps(g, breakTicks)
	if g.breakEnd != 0 || a.kills != 0 || !a.alive {
		t.Fatalf("new round did not start cleanly: breakEnd=%d kills=%d alive=%v", g.breakEnd, a.kills, a.alive)
	}
}

func TestJetpackLiftsThenGravityLands(t *testing.T) {
	g, a, _ := arena(t, 500, 1082, 1900, 1082)
	a.in = Input{MY: -1}
	steps(g, 20)
	if a.y > 1082-60 || a.fuel >= maxFuel {
		t.Fatalf("jetpack did not lift: y=%.1f fuel=%.1f", a.y, a.fuel)
	}
	a.in = Input{}
	steps(g, 3*TickRate)
	if a.y < 1082-1 || a.vy != 0 {
		t.Fatalf("did not land back on the floor: y=%.1f vy=%.1f", a.y, a.vy)
	}
}

func TestGrenadeHurtsNearbyPlayer(t *testing.T) {
	g, a, b := arena(t, 950, 1022, 1060, 1022)
	a.in = Input{AY: 1, Nade: true} // dropped at a's feet, b is inside the blast
	g.step()
	a.in = Input{}
	if a.nades != maxNades-1 || len(g.grenades) != 1 {
		t.Fatalf("no grenade thrown: nades=%d live=%d", a.nades, len(g.grenades))
	}
	var boom, hit bool
	for range 3 * TickRate {
		g.step()
		for _, e := range g.events {
			boom = boom || e.K == "boom"
			hit = hit || (e.K == "hit" && e.V == "b")
		}
		g.events = g.events[:0]
	}
	if !boom || !hit {
		t.Fatalf("boom=%v hit b=%v (b.hp=%d)", boom, hit, b.hp)
	}
}

// 16 players running and firing must stay far below the 33 ms tick budget.
func TestTickCostWithFullArena(t *testing.T) {
	g := New()
	g.SetMode("chaos", "test") // the most bullets
	for i := range maxPlayers {
		id := string(rune('a' + i))
		_ = g.Join(id, id, make(chan []byte, 1))
		a := float64(i)
		g.players[id].in = Input{MX: math.Cos(a), MY: math.Sin(a), AX: math.Sin(a), AY: math.Cos(a), Fire: true}
	}
	start := time.Now()
	n := 10 * TickRate
	for range n {
		g.step()
		_ = g.snapshot()
		g.events = g.events[:0]
	}
	per := time.Since(start) / time.Duration(n)
	t.Logf("avg tick incl. snapshot: %v (%d bullets live)", per, len(g.bullets))
	if per > 5*time.Millisecond {
		t.Fatalf("tick too slow: %v", per)
	}
}
