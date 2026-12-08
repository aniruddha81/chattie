package lights

import (
	"maps"
	"sync/atomic"
	"testing"
	"time"
)

func TestCommand(t *testing.T) {
	l := &Lights{on: map[string]bool{"red": true}, fake: true} // red on, green off
	cases := []struct {
		in   string
		want map[string]bool
		ok   bool
	}{
		{"/red", map[string]bool{"red": false}, true},                                                 // toggle off
		{"/GREEN", map[string]bool{"green": true}, true},                                              // toggle on
		{"/all", map[string]bool{"red": false, "green": false, "blue": false, "yellow": false}, true}, // something on -> all off
		{"/green off", map[string]bool{"green": false}, true},
		{"/all on", map[string]bool{"red": true, "green": true, "blue": true, "yellow": true}, true},
		{"/YELLOW on", map[string]bool{"yellow": true}, true},
		{"/purple", nil, false},
		{"/red maybe", nil, false},
		{"red", nil, false},
		{"/red on now", nil, false},
	}
	for _, c := range cases {
		got, ok := l.Command(c.in)
		if ok != c.ok || !maps.Equal(got, c.want) {
			t.Errorf("%q: got %v %v, want %v %v", c.in, got, ok, c.want, c.ok)
		}
	}

	off := &Lights{on: map[string]bool{}, fake: true}
	if got, _ := off.Command("/all"); !maps.Equal(got, map[string]bool{"red": true, "green": true, "blue": true, "yellow": true}) {
		t.Errorf("/all with everything off: got %v, want all on", got)
	}
}

func TestStatusFake(t *testing.T) {
	l := &Lights{on: map[string]bool{}, fake: true}
	if err := l.Set("red", true); err != nil {
		t.Fatal(err)
	}
	if got := l.Status(); got != "red=on green=off blue=off yellow=off" {
		t.Fatalf("status %q", got)
	}
	if err := l.Set("purple", true); err == nil {
		t.Fatal("expected error for unknown light")
	}
}

func TestPulseRestoresStateAfterOverlap(t *testing.T) {
	l := &Lights{on: map[string]bool{"green": true}, fake: true}
	l.Pulse("red", 30*time.Millisecond)
	time.Sleep(10 * time.Millisecond)
	l.Pulse("red", 30*time.Millisecond) // overlaps the first
	l.Pulse("green", 10*time.Millisecond)
	if !l.Get("red") {
		t.Fatal("red should be on during the pulse")
	}
	time.Sleep(25 * time.Millisecond) // first red pulse over, second still running
	if !l.Get("red") {
		t.Fatal("red went off while a pulse was still running")
	}
	time.Sleep(30 * time.Millisecond)
	if l.Get("red") || !l.Get("green") {
		t.Fatalf("after pulses: red=%v (want off), green=%v (want on, as before)", l.Get("red"), l.Get("green"))
	}
}

func TestPlayRestoresAndCanBeStopped(t *testing.T) {
	Moods["test"] = []Step{{[]string{"red"}, 10 * time.Millisecond}, {[]string{"green"}, 10 * time.Millisecond}}
	defer delete(Moods, "test")

	l := &Lights{on: map[string]bool{"green": true}, fake: true}
	if l.Play("nope", time.Second) {
		t.Fatal("unknown mood should not play")
	}
	if !l.Play("test", 60*time.Millisecond) || !l.Playing() {
		t.Fatal("rhythm should be playing")
	}
	time.Sleep(5 * time.Millisecond)
	if !l.Get("red") || l.Get("green") {
		t.Fatal("first beat: want red only")
	}
	l.Play("test", 60*time.Millisecond) // replacing keeps the original state to restore
	time.Sleep(100 * time.Millisecond)
	if l.Playing() || l.Get("red") || !l.Get("green") {
		t.Fatalf("after rhythm: playing=%v red=%v green=%v, want restored (green only)", l.Playing(), l.Get("red"), l.Get("green"))
	}

	l.Play("test", time.Hour)
	l.StopRhythm()
	time.Sleep(15 * time.Millisecond) // a stopped rhythm must not set another beat
	if l.Playing() || l.Get("red") || !l.Get("green") {
		t.Fatal("StopRhythm should restore green only")
	}
}

func TestPulseDuringRhythmShowsAndHandsBack(t *testing.T) {
	Moods["test"] = []Step{{nil, time.Hour}} // one long beat: everything off
	defer delete(Moods, "test")

	var changes atomic.Int32
	l := &Lights{on: map[string]bool{"red": true}, fake: true}
	l.OnChange = func() { changes.Add(1) }
	l.Play("test", time.Hour)
	time.Sleep(5 * time.Millisecond)
	l.Pulse("red", 20*time.Millisecond)
	if !l.Get("red") {
		t.Fatal("a game flash must show during a rhythm")
	}
	time.Sleep(40 * time.Millisecond)
	if l.Get("red") {
		t.Fatal("after the flash the light belongs to the beat again (off)")
	}
	l.StopRhythm()
	if !l.Get("red") || changes.Load() < 4 {
		t.Fatalf("stop: red=%v (want on, as before), OnChange ran %d times", l.Get("red"), changes.Load())
	}
}
