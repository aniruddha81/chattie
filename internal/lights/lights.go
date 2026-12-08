// Package lights drives LEDs wired through an active-low relay module
// (LOW = relay ON) using the Raspberry Pi's pinctrl tool.
package lights

import (
	"fmt"
	"log"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// Names in display order, and the BCM GPIO pin of each relay input.
var (
	Names = []string{"red", "green", "blue", "yellow"}
	pins  = map[string]string{"red": "17", "green": "27", "blue": "22", "yellow": "23"} // relay IN1..IN4
)

type Lights struct {
	mu     sync.Mutex
	on     map[string]bool
	fake   bool           // no pinctrl (dev PC): only log
	pulses map[string]int // pulses running per light
	base   map[string]bool
	rhythm int             // id of the playing rhythm; bumped to stop it
	rbase  map[string]bool // state to restore when the rhythm ends; nil = none playing
	beat   map[string]bool // state the current beat wants, for a Pulse ending mid-rhythm

	// OnChange, if set before use, runs after a rhythm beat or Pulse changes
	// the lights (not after Set), so the web page can follow them.
	OnChange func()
}

// Step is one beat of a rhythm: these lights on (the rest off) for For.
type Step struct {
	On  []string
	For time.Duration
}

const ms = time.Millisecond

// Moods maps a mood to its rhythm. Relays click and wear, so no step is
// shorter than 150ms and every rhythm stops on its own (see Play).
var Moods = map[string][]Step{
	"happy":   {{on("red"), 250 * ms}, {on("green"), 250 * ms}, {on("blue"), 250 * ms}, {on("yellow"), 250 * ms}}, // chase
	"excited": {{on("red", "blue"), 150 * ms}, {on("green", "yellow"), 150 * ms}, {on("red", "blue"), 150 * ms}, {on("green", "yellow"), 150 * ms}, {Names, 300 * ms}, {nil, 300 * ms}},
	"love":    {{on("red"), 150 * ms}, {nil, 150 * ms}, {on("red"), 150 * ms}, {nil, 800 * ms}}, // heartbeat
	"calm":    {{on("green", "blue"), 2000 * ms}, {nil, 2000 * ms}},                             // slow breathing
	"sad":     {{on("blue"), 1500 * ms}, {nil, 1500 * ms}},
	"lonely":  {{on("blue"), 200 * ms}, {nil, 2500 * ms}},
	"angry":   {{on("red"), 150 * ms}, {on("yellow"), 150 * ms}},
	"scared":  {{on("red"), 150 * ms}, {nil, 400 * ms}, {on("blue", "yellow"), 150 * ms}, {nil, 150 * ms}, {on("green"), 150 * ms}, {nil, 700 * ms}},
	"sleepy":  {{on("yellow"), 500 * ms}, {nil, 3500 * ms}},
	"bored":   {{on("yellow"), 1000 * ms}, {on("blue"), 1000 * ms}},
}

func on(names ...string) []string { return names }

// MoodNames returns the moods in a stable order, for the AI's schema.
func MoodNames() []string {
	return slices.Sorted(maps.Keys(Moods))
}

// Play runs a mood's rhythm for d, then restores the lights as they were
// before. A new Play replaces the running rhythm; false for an unknown mood.
// A beat skips any light a game Pulse holds, so flashes still show.
func (l *Lights) Play(mood string, d time.Duration) bool {
	steps, ok := Moods[mood]
	if !ok {
		return false
	}
	l.mu.Lock()
	l.rhythm++
	id := l.rhythm
	if l.rbase == nil {
		l.rbase, l.beat = map[string]bool{}, map[string]bool{}
		for _, n := range Names {
			l.rbase[n] = l.on[n]
			if l.pulses[n] > 0 {
				l.rbase[n] = l.base[n] // the state under the flash
			}
		}
	}
	l.mu.Unlock()

	go func() {
		end := time.Now().Add(d)
		for i := 0; time.Now().Before(end); i++ {
			s := steps[i%len(steps)]
			l.mu.Lock()
			if id != l.rhythm { // replaced or stopped
				l.mu.Unlock()
				return
			}
			for _, n := range Names {
				l.beat[n] = slices.Contains(s.On, n)
				if l.pulses[n] == 0 {
					l.logErr(l.set(n, l.beat[n]))
				}
			}
			l.mu.Unlock()
			l.changed()
			time.Sleep(s.For)
		}
		l.mu.Lock()
		if id == l.rhythm {
			l.endRhythm()
		}
		l.mu.Unlock()
		l.changed()
	}()
	return true
}

// StopRhythm ends a playing rhythm now and restores the lights.
func (l *Lights) StopRhythm() {
	l.mu.Lock()
	playing := l.rbase != nil
	l.endRhythm()
	l.mu.Unlock()
	if playing {
		l.changed()
	}
}

func (l *Lights) Playing() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rbase != nil
}

// endRhythm needs l.mu held.
func (l *Lights) endRhythm() {
	if l.rbase == nil {
		return
	}
	l.rhythm++
	for n, on := range l.rbase {
		if l.pulses[n] > 0 {
			l.base[n] = on // the flash restores it when it ends
		} else {
			l.logErr(l.set(n, on))
		}
	}
	l.rbase, l.beat = nil, nil
}

// changed tells OnChange; call it without l.mu held.
func (l *Lights) changed() {
	if l.OnChange != nil {
		l.OnChange()
	}
}

func (l *Lights) logErr(err error) {
	if err != nil {
		log.Printf("lights: %v", err)
	}
}

// Pulse lights a LED for d, then restores the state it had before the first
// of any overlapping pulses (game effects must not change what users set),
// or the current beat if a rhythm is playing.
// shortcut: a user toggle during a pulse is undone when it ends; fine for short flashes.
func (l *Lights) Pulse(name string, d time.Duration) {
	l.mu.Lock()
	if l.pulses == nil {
		l.pulses, l.base = map[string]int{}, map[string]bool{}
	}
	if l.pulses[name] == 0 {
		l.base[name] = l.on[name]
	}
	l.pulses[name]++
	l.logErr(l.set(name, true))
	l.mu.Unlock()
	l.changed()

	time.AfterFunc(d, func() {
		l.mu.Lock()
		l.pulses[name]--
		last := l.pulses[name] == 0
		if last {
			to := l.base[name]
			if l.rbase != nil {
				to = l.beat[name]
			}
			l.logErr(l.set(name, to))
		}
		l.mu.Unlock()
		if last {
			l.changed()
		}
	})
}

// New switches every relay off so nothing lights up on its own at boot.
func New() *Lights {
	_, err := exec.LookPath("pinctrl")
	l := &Lights{on: map[string]bool{}, fake: err != nil}
	if l.fake {
		log.Printf("lights: pinctrl not found, running without GPIO")
	}
	for _, n := range Names {
		if err := l.Set(n, false); err != nil {
			log.Printf("lights: %v", err)
		}
	}
	return l
}

func (l *Lights) Set(name string, on bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.set(name, on)
}

// set needs l.mu held.
func (l *Lights) set(name string, on bool) error {
	pin, ok := pins[name]
	if !ok {
		return fmt.Errorf("unknown light %q", name)
	}
	if !l.fake {
		level := "dh" // HIGH = relay off
		if on {
			level = "dl"
		}
		if out, err := exec.Command("pinctrl", "set", pin, "op", level).CombinedOutput(); err != nil {
			return fmt.Errorf("pinctrl %s: %v %s", name, err, out)
		}
	}
	l.on[name] = on
	return nil
}

func (l *Lights) Get(name string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.on[name]
}

// Status renders the state as "red=on green=off", which is also the
// wire format of the "lights" WebSocket message.
func (l *Lights) Status() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	parts := make([]string, len(Names))
	for i, n := range Names {
		parts[i] = n + "=" + onOff(l.on[n])
	}
	return strings.Join(parts, " ")
}

// Command turns a chat command into the state each light should get:
// "/red" toggles red, "/all" turns everything off if any light is on,
// else on; "/red on" and "/all off" set it explicitly. ok is false when
// text is not a light command.
func (l *Lights) Command(text string) (want map[string]bool, ok bool) {
	f := strings.Fields(strings.ToLower(text))
	if len(f) < 1 || len(f) > 2 || !strings.HasPrefix(f[0], "/") {
		return nil, false
	}
	var names []string
	switch name := strings.TrimPrefix(f[0], "/"); {
	case name == "all":
		names = Names
	case pins[name] != "":
		names = []string{name}
	default:
		return nil, false
	}

	var on bool
	switch {
	case len(f) == 2 && (f[1] == "on" || f[1] == "off"):
		on = f[1] == "on"
	case len(f) == 2:
		return nil, false
	default: // toggle
		on = true
		for _, n := range names {
			if l.Get(n) {
				on = false
			}
		}
	}

	want = map[string]bool{}
	for _, n := range names {
		want[n] = on
	}
	return want, true
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
