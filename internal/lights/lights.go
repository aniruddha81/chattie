// Package lights drives LEDs wired through an active-low relay module
// (LOW = relay ON) using the Raspberry Pi's pinctrl tool.
package lights

import (
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Names in display order, and the BCM GPIO pin of each relay input.
var (
	Names = []string{"red", "green"}
	pins  = map[string]string{"red": "17", "green": "27"} // relay IN1, IN2
)

type Lights struct {
	mu     sync.Mutex
	on     map[string]bool
	fake   bool           // no pinctrl (dev PC): only log
	pulses map[string]int // pulses running per light
	base   map[string]bool
}

// Pulse lights a LED for d, then restores the state it had before the first
// of any overlapping pulses (game effects must not change what users set).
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
	l.mu.Unlock()

	if err := l.Set(name, true); err != nil {
		log.Printf("lights: %v", err)
	}
	time.AfterFunc(d, func() {
		l.mu.Lock()
		l.pulses[name]--
		last, base := l.pulses[name] == 0, l.base[name]
		l.mu.Unlock()
		if last {
			if err := l.Set(name, base); err != nil {
				log.Printf("lights: %v", err)
			}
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
	pin, ok := pins[name]
	if !ok {
		return fmt.Errorf("unknown light %q", name)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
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
