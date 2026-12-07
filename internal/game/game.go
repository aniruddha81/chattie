// Package game runs "Relay Rumble", a side-view jetpack shooter. The server
// is authoritative: phones send only their sticks, the game simulates
// TickRate times per second and sends every player the whole state.
package game

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"math"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	TickRate      = 30
	worldW        = 2400.0
	worldH        = 1200.0
	gravity       = 1500.0 // units per second²
	jetAccel      = 2700.0
	maxRise       = 430.0
	maxFall       = 900.0
	maxFuel       = 100.0
	fuelBurn      = 1.4 // per tick of jetting: ~2.4 s of flight
	fuelRegen     = 0.7
	maxNades      = 3
	nadeFuse      = 2 * TickRate
	blastR        = 150.0
	blastDmg      = 95
	regenDelay    = 4 * TickRate // health starts coming back after this long unhurt
	playerR       = 18.0
	pickupR       = 16.0
	maxHP         = 100
	baseSpeed     = 260.0 // units per second
	dashSpeed     = 800.0
	dashTicks     = 5
	dashCooldown  = 45
	shieldTicks   = TickRate // spawn protection
	respawnTicks  = 2 * TickRate
	roundTicks    = 180 * TickRate
	breakTicks    = 8 * TickRate
	pickupRespawn = 12 * TickRate
	maxPlayers    = 16
	dt            = 1.0 / TickRate
)

type rect struct{ X, Y, W, H float64 }

// The valley, seen from the side (y grows downwards). Mirror-symmetric, so
// no spawn side has an advantage. The phones draw these as ground, boulders
// and rock ledges.
var walls = []rect{
	{0, 1100, 2400, 100},                        // valley floor
	{0, 1000, 400, 100}, {2000, 1000, 400, 100}, // side hills
	{900, 1040, 600, 60},                      // centre mound
	{640, 1040, 70, 60}, {1690, 1040, 70, 60}, // boulders
	{250, 780, 300, 36}, {1850, 780, 300, 36},
	{700, 820, 260, 36}, {1440, 820, 260, 36},
	{1020, 620, 360, 40},
	{450, 520, 240, 34}, {1710, 520, 240, 34},
	{1050, 330, 300, 34},
	{150, 320, 220, 34}, {2030, 320, 220, 34},
}

var spawns = [][2]float64{
	{80, 980}, {2320, 980}, {500, 1080}, {1900, 1080},
	{830, 800}, {1570, 800}, {330, 300}, {2070, 300},
}

type weapon struct {
	dmg, pellets, ammo, every, ttl int // every: ticks between shots
	speed, spread                  float64
}

var weapons = map[string]weapon{
	"pistol":  {dmg: 22, pellets: 1, every: 9, ttl: 30, speed: 950, spread: 0.03},
	"shotgun": {dmg: 14, pellets: 6, ammo: 10, every: 24, ttl: 14, speed: 850, spread: 0.32},
	"rapid":   {dmg: 10, pellets: 1, ammo: 60, every: 3, ttl: 28, speed: 1050, spread: 0.09},
	"sniper":  {dmg: 75, pellets: 1, ammo: 8, every: 36, ttl: 40, speed: 1900, spread: 0.004}, // < 36 units per half-step, so it cannot skip a player
}

// Mode changes the rules for everyone; Pi-AI picks them from chat.
type Mode struct {
	Name, Label         string
	Speed, Damage, Rate float64 // multipliers; Rate < 1 fires faster
	Weapon              string  // forced weapon with endless ammo, "" for normal pickups
}

var Modes = []Mode{
	{"normal", "Normal", 1, 1, 1, ""},
	{"speed", "Speed rush", 1.5, 1, 0.7, ""},
	{"shotguns", "Shotguns only", 1, 1, 1, "shotgun"},
	{"glass", "One-shot kills", 1, 10, 1, ""},
	{"chaos", "Chaos", 1.4, 2, 0.5, "rapid"},
}

// ModeNames lists the mode names, e.g. for the AI's answer schema.
func ModeNames() []string {
	names := make([]string, len(Modes))
	for i, m := range Modes {
		names[i] = m.Name
	}
	return names
}

// Input is what a phone sends: move and aim sticks, each -1..1. Move stick
// up (MY < 0) fires the jetpack.
type Input struct {
	MX   float64 `json:"mx"`
	MY   float64 `json:"my"`
	AX   float64 `json:"ax"`
	AY   float64 `json:"ay"`
	Fire bool    `json:"fire"`
	Dash bool    `json:"dash"`
	Nade bool    `json:"nade"`
}

type Player struct {
	ID, Name              string
	hue                   int
	x, y, aimX, aimY      float64
	vx, vy, fuel          float64
	jet                   bool
	nades, nadeReady      int
	lastHurt              int
	hp                    int
	alive                 bool
	weapon                string
	ammo                  int // 0 = endless
	kills, deaths, streak int
	in                    Input
	respawnAt, lastShot   int
	dashUntil, dashReady  int
	dashX, dashY          float64
	shieldUntil           int
	send                  chan []byte
}

type bullet struct {
	id            int
	x, y, vx, vy  float64
	ttl, dmg      int
	owner, weapon string
}

type grenade struct {
	id           int
	x, y, vx, vy float64
	fuse         int
	owner        string
}

type pickup struct {
	kind      string
	x, y      float64
	active    bool
	respawnAt int
}

// Event is something the phones show: kill feed, hit marker, banner.
type Event struct {
	K  string `json:"k"`           // kill, hit, say, mode, round, pick
	A  string `json:"a,omitempty"` // actor (name, or id for hit/pick)
	V  string `json:"v,omitempty"` // victim
	N  int    `json:"n,omitempty"`
	X  string `json:"x,omitempty"`  // text or weapon
	PX int    `json:"px,omitempty"` // where, for boom
	PY int    `json:"py,omitempty"`
}

type Game struct {
	mu       sync.Mutex
	tick     int
	players  map[string]*Player
	bullets  []*bullet
	grenades []*grenade
	nextID   int
	pickups  []*pickup
	mode     Mode
	roundEnd int
	breakEnd int // > 0 while the between-rounds scoreboard shows
	events   []Event
	rng      *rand.Rand

	// Hooks run in their own goroutine, so they may call back into the game.
	OnKill     func(killer, victim string, streak, endedStreak int)
	OnRoundEnd func(summary string)
}

func New() *Game {
	g := &Game{players: map[string]*Player{}, mode: Modes[0], rng: rand.New(rand.NewPCG(1, uint64(time.Now().UnixNano())))}
	for _, p := range [][3]any{
		{"health", 1200.0, 598.0}, {"health", 1200.0, 1018.0},
		{"shotgun", 570.0, 498.0}, {"shotgun", 1830.0, 498.0},
		{"rapid", 400.0, 758.0}, {"rapid", 2000.0, 758.0},
		{"sniper", 1200.0, 308.0},
		{"nades", 260.0, 298.0}, {"nades", 2140.0, 298.0},
	} {
		g.pickups = append(g.pickups, &pickup{kind: p[0].(string), x: p[1].(float64), y: p[2].(float64), active: true})
	}
	g.roundEnd = roundTicks
	return g
}

// Run steps the game TickRate times a second and sends each player the state.
func (g *Game) Run() {
	t := time.NewTicker(time.Second / TickRate)
	defer t.Stop()
	var busy, maxGap time.Duration
	var n int
	prev := time.Now()
	for range t.C {
		start := time.Now()
		maxGap = max(maxGap, start.Sub(prev)) // > 33 ms means the Pi itself was late, not the network
		prev = start
		g.mu.Lock()
		g.step()
		if len(g.players) > 0 {
			data, err := json.Marshal(g.snapshot())
			if err == nil {
				for _, p := range g.players {
					select {
					case p.send <- data:
					default: // slow phone: skip this frame, the next one has the full state anyway
					}
				}
			}
		}
		g.events = g.events[:0]
		players := len(g.players)
		g.mu.Unlock()

		busy += time.Since(start)
		if n++; n == 30*TickRate {
			if players > 0 {
				log.Printf("game: %d players, avg tick %.2f ms of %d ms budget, worst gap between ticks %d ms",
					players, float64(busy.Microseconds())/float64(n)/1000, 1000/TickRate, maxGap.Milliseconds())
			}
			busy, maxGap, n = 0, 0, 0
		}
	}
}

var ErrFull = errors.New("arena is full")

// Join adds a player, or moves an existing one to a new connection.
func (g *Game) Join(id, name string, send chan []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p, ok := g.players[id]; ok {
		p.send, p.Name = send, name
		return nil
	}
	if len(g.players) >= maxPlayers {
		return ErrFull
	}
	h := fnv.New32a()
	h.Write([]byte(id))
	p := &Player{ID: id, Name: name, hue: int(h.Sum32() % 360), send: send, aimX: 1}
	g.players[id] = p
	if g.breakEnd == 0 {
		g.spawn(p)
	}
	return nil
}

// Leave removes the player if send is still its connection (a reconnect
// may have replaced it).
func (g *Game) Leave(id string, send chan []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p, ok := g.players[id]; ok && p.send == send {
		delete(g.players, id)
	}
}

func (g *Game) SetInput(id string, in Input) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p, ok := g.players[id]; ok {
		p.in = in
	}
}

// SetMode switches the rules now. changed is false for an unknown or the current mode.
func (g *Game) SetMode(name, by string) (label string, changed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, m := range Modes {
		if m.Name != name {
			continue
		}
		if m.Name == g.mode.Name {
			return m.Label, false
		}
		old := g.mode
		g.mode = m
		for _, p := range g.players {
			if m.Weapon != "" || p.weapon == old.Weapon {
				p.weapon, p.ammo = g.defaultWeapon(), 0
			}
		}
		g.events = append(g.events, Event{K: "mode", X: m.Label, A: by})
		return m.Label, true
	}
	return "", false
}

// Say shows a banner on every phone (Pi-AI commentary).
func (g *Game) Say(text string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events = append(g.events, Event{K: "say", X: text})
}

func (g *Game) defaultWeapon() string {
	if g.mode.Weapon != "" {
		return g.mode.Weapon
	}
	return "pistol"
}

// --- simulation: everything below runs with g.mu held ---

func (g *Game) step() {
	g.tick++
	if g.breakEnd > 0 {
		if g.tick >= g.breakEnd {
			g.startRound()
		}
		return
	}
	if g.tick >= g.roundEnd {
		g.endRound()
		return
	}
	for _, p := range g.players {
		if !p.alive {
			if g.tick >= p.respawnAt {
				g.spawn(p)
			}
			continue
		}
		g.move(p)
		g.shoot(p)
		g.throw(p)
		g.collect(p)
		if p.hp < maxHP && g.tick-p.lastHurt > regenDelay && g.tick%6 == 0 {
			p.hp++
		}
	}
	g.moveBullets()
	g.moveGrenades()
	for _, k := range g.pickups {
		if !k.active && g.tick >= k.respawnAt {
			k.active = true
		}
	}
}

func (g *Game) move(p *Player) {
	mx, my := clampLen(p.in.MX, p.in.MY)
	if l := math.Hypot(p.in.AX, p.in.AY); l > 0.2 {
		p.aimX, p.aimY = p.in.AX/l, p.in.AY/l
	}
	if p.in.Dash && g.tick >= p.dashReady {
		p.dashX, p.dashY = mx, my
		if mx == 0 && my == 0 {
			p.dashX, p.dashY = p.aimX, p.aimY
		}
		if l := math.Hypot(p.dashX, p.dashY); l > 0 {
			p.dashX, p.dashY = p.dashX/l, p.dashY/l
		}
		p.dashUntil, p.dashReady = g.tick+dashTicks, g.tick+dashCooldown
	}
	p.jet = my < -0.35 && p.fuel > 0
	if p.jet {
		p.vy -= jetAccel * dt
		p.fuel = math.Max(0, p.fuel-fuelBurn)
	} else {
		p.fuel = math.Min(maxFuel, p.fuel+fuelRegen)
	}
	p.vy = clamp(p.vy+gravity*dt, -maxRise*g.mode.Speed, maxFall)
	p.vx += (mx*baseSpeed*g.mode.Speed - p.vx) * 0.35 // eases, so blasts can still push a player
	if g.tick < p.dashUntil {
		p.vx, p.vy = p.dashX*dashSpeed, p.dashY*dashSpeed
	}
	wx, wy := p.x+p.vx*dt, p.y+p.vy*dt
	p.x, p.y = collide(wx, wy)
	if (p.y < wy-0.01 && p.vy > 0) || (p.y > wy+0.01 && p.vy < 0) { // landed, or bumped a ceiling
		p.vy = 0
	}
	if math.Abs(p.x-wx) > 0.01 {
		p.vx = 0
	}
}

// collide pushes a player circle out of the walls and back into the arena.
func collide(x, y float64) (float64, float64) {
	for _, w := range walls {
		cx, cy := clamp(x, w.X, w.X+w.W), clamp(y, w.Y, w.Y+w.H)
		dx, dy := x-cx, y-cy
		d := math.Hypot(dx, dy)
		switch {
		case d >= playerR:
		case d > 0:
			x, y = cx+dx/d*playerR, cy+dy/d*playerR
		default: // centre inside the wall: leave by the nearest side
			left, right, top, bottom := x-w.X, w.X+w.W-x, y-w.Y, w.Y+w.H-y
			switch math.Min(math.Min(left, right), math.Min(top, bottom)) {
			case left:
				x = w.X - playerR
			case right:
				x = w.X + w.W + playerR
			case top:
				y = w.Y - playerR
			default:
				y = w.Y + w.H + playerR
			}
		}
	}
	return clamp(x, playerR, worldW-playerR), clamp(y, playerR, worldH-playerR)
}

func (g *Game) shoot(p *Player) {
	w := weapons[p.weapon]
	every := max(1, int(math.Round(float64(w.every)*g.mode.Rate)))
	if !p.in.Fire || g.tick-p.lastShot < every {
		return
	}
	p.lastShot = g.tick
	base := math.Atan2(p.aimY, p.aimX)
	for range w.pellets {
		a := base + (g.rng.Float64()*2-1)*w.spread
		cos, sin := math.Cos(a), math.Sin(a)
		g.nextID++
		g.bullets = append(g.bullets, &bullet{
			id: g.nextID, x: p.x + cos*(playerR+4), y: p.y + sin*(playerR+4),
			vx: cos * w.speed, vy: sin * w.speed, ttl: w.ttl,
			dmg: int(float64(w.dmg) * g.mode.Damage), owner: p.ID, weapon: p.weapon,
		})
	}
	if p.ammo > 0 {
		if p.ammo--; p.ammo == 0 {
			p.weapon = g.defaultWeapon()
		}
	}
}

func (g *Game) throw(p *Player) {
	if !p.in.Nade || p.nades == 0 || g.tick < p.nadeReady {
		return
	}
	p.nades--
	p.nadeReady = g.tick + TickRate/2
	g.nextID++
	g.grenades = append(g.grenades, &grenade{id: g.nextID, x: p.x, y: p.y - 6,
		vx: p.aimX*650 + p.vx*0.5, vy: p.aimY*650 - 150, fuse: nadeFuse, owner: p.ID})
}

func (g *Game) moveGrenades() {
	live := g.grenades[:0]
	for _, n := range g.grenades {
		n.vy += gravity * dt
		if x := n.x + n.vx*dt; x < 0 || x > worldW || inWall(x, n.y) {
			n.vx = -n.vx * 0.5
		} else {
			n.x = x
		}
		if y := n.y + n.vy*dt; y < 0 || y > worldH || inWall(n.x, y) {
			n.vy, n.vx = -n.vy*0.4, n.vx*0.8
		} else {
			n.y = y
		}
		if n.fuse--; n.fuse > 0 {
			live = append(live, n)
			continue
		}
		g.events = append(g.events, Event{K: "boom", A: n.owner, PX: int(n.x), PY: int(n.y)})
		for _, p := range g.players {
			dx, dy := p.x-n.x, p.y-n.y
			d := math.Hypot(dx, dy)
			if !p.alive || d >= blastR {
				continue
			}
			f := 1 - d/blastR
			if d > 0 {
				p.vx += dx / d * 700 * f
				p.vy += dy/d*700*f - 250*f
			}
			dmg := int(blastDmg * f)
			if p.ID == n.owner {
				dmg /= 2
			}
			g.hurt(p, n.owner, dmg, "grenade")
		}
	}
	clear(g.grenades[len(live):])
	g.grenades = live
}

func (g *Game) collect(p *Player) {
	for _, k := range g.pickups {
		if !k.active || math.Hypot(p.x-k.x, p.y-k.y) > playerR+pickupR {
			continue
		}
		switch {
		case k.kind == "health":
			if p.hp >= maxHP {
				continue
			}
			p.hp = min(maxHP, p.hp+50)
		case k.kind == "nades":
			if p.nades >= maxNades {
				continue
			}
			p.nades = maxNades
		case g.mode.Weapon != "":
			continue // forced-weapon mode: weapon crates stay put
		default:
			p.weapon, p.ammo = k.kind, weapons[k.kind].ammo
		}
		k.active, k.respawnAt = false, g.tick+pickupRespawn
		g.events = append(g.events, Event{K: "pick", A: p.ID, X: k.kind})
	}
}

func (g *Game) moveBullets() {
	live := g.bullets[:0]
next:
	for _, b := range g.bullets {
		for range 2 { // two half-steps so fast bullets cannot skip a player
			b.x += b.vx * dt / 2
			b.y += b.vy * dt / 2
			if b.x < 0 || b.y < 0 || b.x > worldW || b.y > worldH || inWall(b.x, b.y) {
				continue next
			}
			for _, p := range g.players {
				if p.alive && p.ID != b.owner && math.Hypot(p.x-b.x, p.y-b.y) < playerR {
					g.hurt(p, b.owner, b.dmg, b.weapon)
					continue next
				}
			}
		}
		if b.ttl--; b.ttl > 0 {
			live = append(live, b)
		}
	}
	clear(g.bullets[len(live):])
	g.bullets = live
}

func (g *Game) hurt(v *Player, owner string, dmg int, weapon string) {
	if !v.alive || g.tick < v.shieldUntil || dmg <= 0 {
		return
	}
	v.lastHurt = g.tick
	g.events = append(g.events, Event{K: "hit", A: owner, V: v.ID, N: dmg})
	if v.hp -= dmg; v.hp > 0 {
		return
	}
	killer := g.players[owner]
	ended := v.streak
	v.alive, v.deaths, v.streak, v.respawnAt = false, v.deaths+1, 0, g.tick+respawnTicks
	name, streak := "someone", 0
	switch {
	case killer == v: // own grenade: a death, but no kill for anyone
		name = v.Name
	case killer != nil:
		killer.kills++
		killer.streak++
		name, streak = killer.Name, killer.streak
	}
	g.events = append(g.events, Event{K: "kill", A: name, V: v.Name, N: streak, X: weapon})
	if g.OnKill != nil && killer != v {
		go g.OnKill(name, v.Name, streak, ended)
	}
}

func (g *Game) spawn(p *Player) {
	best, bestD := spawns[0], -1.0
	for _, s := range spawns { // the spawn farthest from everyone alive
		d := math.MaxFloat64
		for _, o := range g.players {
			if o.alive && o != p {
				d = math.Min(d, math.Hypot(o.x-s[0], o.y-s[1]))
			}
		}
		if d > bestD {
			best, bestD = s, d
		}
	}
	p.x, p.y = best[0], best[1]
	p.hp, p.alive = maxHP, true
	p.vx, p.vy, p.fuel, p.jet, p.nades = 0, 0, maxFuel, false, maxNades
	p.weapon, p.ammo = g.defaultWeapon(), 0
	p.shieldUntil, p.dashReady = g.tick+shieldTicks, g.tick
}

func (g *Game) endRound() {
	ranked := g.ranked()
	winner, kills := "", 0
	if len(ranked) > 0 && ranked[0].kills > 0 {
		winner, kills = ranked[0].Name, ranked[0].kills
	}
	g.events = append(g.events, Event{K: "round", A: winner, N: kills})
	g.breakEnd = g.tick + breakTicks
	g.bullets, g.grenades = nil, nil
	if g.OnRoundEnd != nil && winner != "" {
		var parts []string
		for _, p := range ranked[:min(5, len(ranked))] {
			parts = append(parts, fmt.Sprintf("%s %d kills %d deaths", p.Name, p.kills, p.deaths))
		}
		go g.OnRoundEnd(strings.Join(parts, ", "))
	}
}

func (g *Game) startRound() {
	g.breakEnd, g.roundEnd = 0, g.tick+roundTicks
	for _, p := range g.players {
		p.kills, p.deaths, p.streak = 0, 0, 0
		p.alive = false
	}
	for _, p := range g.players {
		g.spawn(p)
	}
	for _, k := range g.pickups {
		k.active = true
	}
}

func (g *Game) ranked() []*Player {
	out := make([]*Player, 0, len(g.players))
	for _, p := range g.players {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].kills != out[j].kills {
			return out[i].kills > out[j].kills
		}
		if out[i].deaths != out[j].deaths {
			return out[i].deaths < out[j].deaths
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// --- wire format: short keys, whole units, every tick ---

type pState struct {
	ID     string  `json:"id"`
	Name   string  `json:"n"`
	Hue    int     `json:"h"`
	X      int     `json:"x"`
	Y      int     `json:"y"`
	A      float64 `json:"a"` // aim angle, radians
	HP     int     `json:"hp"`
	Alive  bool    `json:"al"`
	Shield bool    `json:"sh,omitempty"`
	Jet    bool    `json:"j,omitempty"`
	Fired  bool    `json:"f,omitempty"` // shot this tick: muzzle flash and sound
	Fuel   int     `json:"fu"`
	Nades  int     `json:"gn"`
	Weapon string  `json:"w"`
	Ammo   int     `json:"am"`
	K      int     `json:"k"`
	D      int     `json:"d"`
	S      int     `json:"s"`
	R      int     `json:"r,omitempty"` // respawn in ticks
}

type snapshot struct {
	T     string   `json:"t"`
	Tick  int      `json:"tick"`
	Left  int      `json:"left"` // seconds left in the round or the break
	Break bool     `json:"brk,omitempty"`
	Mode  string   `json:"mode"`
	Speed float64  `json:"spd"` // move speed, for the phone's own prediction
	P     []pState `json:"p"`
	B     [][3]int `json:"b"` // id, x, y
	G     [][3]int `json:"g"` // grenades: id, x, y
	K     []kState `json:"k"`
	E     []Event  `json:"e,omitempty"`
}

type kState struct {
	Kind string `json:"t"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
}

func (g *Game) snapshot() snapshot {
	s := snapshot{T: "s", Tick: g.tick, Mode: g.mode.Label, Speed: baseSpeed * g.mode.Speed, E: g.events,
		P: make([]pState, 0, len(g.players)), B: make([][3]int, 0, len(g.bullets)), G: make([][3]int, 0, len(g.grenades))}
	s.Left = (g.roundEnd - g.tick) / TickRate
	if g.breakEnd > 0 {
		s.Left, s.Break = (g.breakEnd-g.tick)/TickRate, true
	}
	for _, p := range g.players {
		ps := pState{ID: p.ID, Name: p.Name, Hue: p.hue, X: int(p.x), Y: int(p.y),
			A: math.Round(math.Atan2(p.aimY, p.aimX)*100) / 100, HP: p.hp, Alive: p.alive,
			Shield: g.tick < p.shieldUntil, Jet: p.alive && p.jet, Fired: p.alive && p.lastShot == g.tick,
			Fuel: int(p.fuel), Nades: p.nades, Weapon: p.weapon, Ammo: p.ammo, K: p.kills, D: p.deaths, S: p.streak}
		if !p.alive {
			ps.R = max(0, p.respawnAt-g.tick)
		}
		s.P = append(s.P, ps)
	}
	for _, b := range g.bullets {
		s.B = append(s.B, [3]int{b.id, int(b.x), int(b.y)})
	}
	for _, n := range g.grenades {
		s.G = append(s.G, [3]int{n.id, int(n.x), int(n.y)})
	}
	for _, k := range g.pickups {
		if k.active {
			s.K = append(s.K, kState{k.kind, int(k.x), int(k.y)})
		}
	}
	return s
}

func inWall(x, y float64) bool {
	for _, w := range walls {
		if x >= w.X && x <= w.X+w.W && y >= w.Y && y <= w.Y+w.H {
			return true
		}
	}
	return false
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

func clampLen(x, y float64) (float64, float64) {
	if math.IsNaN(x) || math.IsNaN(y) {
		return 0, 0
	}
	if l := math.Hypot(x, y); l > 1 {
		return x / l, y / l
	}
	return x, y
}
