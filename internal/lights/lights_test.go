package lights

import (
	"maps"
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
		{"/red", map[string]bool{"red": false}, true},                 // toggle off
		{"/GREEN", map[string]bool{"green": true}, true},              // toggle on
		{"/all", map[string]bool{"red": false, "green": false}, true}, // something on -> all off
		{"/green off", map[string]bool{"green": false}, true},
		{"/all on", map[string]bool{"red": true, "green": true}, true},
		{"/blue", nil, false},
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
	if got, _ := off.Command("/all"); !maps.Equal(got, map[string]bool{"red": true, "green": true}) {
		t.Errorf("/all with everything off: got %v, want all on", got)
	}
}

func TestStatusFake(t *testing.T) {
	l := &Lights{on: map[string]bool{}, fake: true}
	if err := l.Set("red", true); err != nil {
		t.Fatal(err)
	}
	if got := l.Status(); got != "red=on green=off" {
		t.Fatalf("status %q", got)
	}
	if err := l.Set("blue", true); err == nil {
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
