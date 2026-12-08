package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAsk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/v1/chat/completions" || req["response_format"] == nil || req["stream"] != true {
			t.Errorf("path %s, response_format %v, stream %v", r.URL.Path, req["response_format"], req["stream"])
		}
		sse(w, `{"reply":" Turning on the \"red\" light. ","red":"on","green":"off"}`)
	}))
	defer srv.Close()

	var seen []string
	c := &Client{URL: srv.URL, Model: "test", Lights: []string{"red", "green"}}
	a, err := c.Ask(context.Background(), "red please", "red=off green=off", func(r string) { seen = append(seen, r) })
	if err != nil {
		t.Fatal(err)
	}
	if a.Reply != `Turning on the "red" light.` {
		t.Errorf("reply %q", a.Reply)
	}
	if len(a.Lights) != 2 || !a.Lights["red"] || a.Lights["green"] {
		t.Errorf("lights %v, want red on, green off", a.Lights)
	}
	if len(seen) < 3 || seen[len(seen)-1] != a.Reply {
		t.Errorf("streamed %q, want several growing pieces ending in the reply", seen)
	}
	for i := 1; i < len(seen); i++ {
		if !strings.HasPrefix(seen[i], seen[i-1]) {
			t.Errorf("piece %q does not extend %q", seen[i], seen[i-1])
		}
	}
}

func TestAskOllamaError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"model not found"}`, http.StatusNotFound)
	}))
	defer srv.Close()

	c := &Client{URL: srv.URL, Model: "missing", Lights: []string{"red"}}
	if _, err := c.Ask(context.Background(), "hi", "", nil); err == nil || !strings.Contains(err.Error(), "model not found") {
		t.Fatalf("got %v, want model not found error", err)
	}
}

// The rule must win even when the model picks something else.
func TestAskRuleOverridesModel(t *testing.T) {
	var schema string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ResponseFormat struct {
				JSONSchema struct{ Schema json.RawMessage } `json:"json_schema"`
			} `json:"response_format"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		schema = string(req.ResponseFormat.JSONSchema.Schema)
		sse(w, `{"reply":"Green on.","red":"off","green":"on"}`)
	}))
	defer srv.Close()

	c := &Client{URL: srv.URL, Lights: []string{"red", "green"}}
	a, err := c.Ask(context.Background(), "It's too DARK in here", "red=off green=off", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Lights["red"] || !a.Lights["green"] {
		t.Fatalf("lights %v, want red and green on", a.Lights)
	}
	if !strings.HasPrefix(schema, `{"type":"object","properties":{"reply"`) {
		t.Errorf("reply must be the first property, schema %s", schema)
	}
}

func TestRuleFor(t *testing.T) {
	allOn, allOff, red, green := only("red", "green", "blue", "yellow"), only(), only("red"), only("green")
	cases := []struct {
		q    string
		want map[string]bool
	}{
		{"it is too dark", allOn},
		{"I can’t see anything", allOn},
		{"party time!", allOn},
		{"STOP!", red},
		{"ok you can go now", green},
		{"good night", allOff},
		{"time to go to sleep", allOff}, // sleep rule comes before go
		{"what is a goroutine?", nil},   // "go" must be a whole word
		{"what is a deadlock?", nil},
	}
	for _, c := range cases {
		if got := RuleFor(c.q); !maps.Equal(got, c.want) {
			t.Errorf("%q: got %v, want %v", c.q, got, c.want)
		}
	}
}

func TestPartialReply(t *testing.T) {
	cases := map[string]string{
		``:                           "",
		`{"rep`:                      "",
		`{"reply":`:                  "",
		`{"reply":"Hel`:              "Hel",
		`{"reply":"Say \"hi`:         `Say "hi`,
		`{"reply":"a\`:               "a",   // half an escape
		`{"reply":"caf\u00`:          "caf", // half a \u escape
		`{"reply":"done","red":"on"`: "done",
	}
	for in, want := range cases {
		if got := partialReply(in); got != want {
			t.Errorf("partialReply(%q) = %q, want %q", in, got, want)
		}
	}
}

// sse answers like llama-server with stream:true, in 3-byte pieces so the
// client sees half-written JSON and escapes.
func sse(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for i := 0; i < len(content); i += 3 {
		piece := content[i:min(i+3, len(content))]
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": piece}}}})
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestModeFor(t *testing.T) {
	cases := map[string]string{
		"chaos mode!":                 "chaos",
		"make the game crazy":         "chaos",
		"shotguns only":               "shotguns",
		"one shot kills mode please":  "glass",
		"speed up the game":           "speed",
		"back to normal mode":         "normal",
		"what is the speed of light?": "", // no game word
		"this round was crazy":        "chaos",
		"how do I play the game":      "",
		"tell me about chaos theory":  "",
	}
	for q, want := range cases {
		if got := ModeFor(q); got != want {
			t.Errorf("ModeFor(%q) = %q, want %q", q, got, want)
		}
	}
}

func TestAskReturnsModeAndComment(t *testing.T) {
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		if fmt.Sprint(lastBody["messages"]) != "" && strings.Contains(fmt.Sprint(lastBody["messages"]), "commentator") {
			sse(w, `{"line":"\"What a comeback from Nadia!\""}`)
			return
		}
		sse(w, `{"reply":"Shotguns it is.","red":"off","green":"off","mode":"shotguns"}`)
	}))
	defer srv.Close()

	c := &Client{URL: srv.URL, Lights: []string{"red", "green"}, Modes: []string{"normal", "shotguns"}}
	a, err := c.Ask(context.Background(), "make everyone use the big guns", "red=off green=off", nil)
	if err != nil || a.Mode != "shotguns" {
		t.Fatalf("Ask mode = %q, err %v", a.Mode, err)
	}
	schema := lastBody["response_format"].(map[string]any)["json_schema"].(map[string]any)["schema"].(map[string]any)
	if enum := schema["properties"].(map[string]any)["mode"].(map[string]any)["enum"]; fmt.Sprint(enum) != "[keep normal shotguns]" {
		t.Errorf("mode enum = %v", enum)
	}

	text, err := c.Comment(context.Background(), "Nadia won the round")
	if err != nil || text != "What a comeback from Nadia!" {
		t.Fatalf("Comment = %q, %v", text, err)
	}
}

func TestMoodFor(t *testing.T) {
	cases := map[string]string{
		"I'm so happy today":        "happy",
		"feeling really ANGRY":      "angry",
		"I'm tired":                 "sleepy",
		"time to go to sleep":       "", // sleep is the lights-off rule, not sleepy
		"what is a madrasa?":        "", // whole words only
		"I can't wait for friday":   "excited",
		"I want to punch something": "angry",
	}
	for q, want := range cases {
		if got := MoodFor(q); got != want {
			t.Errorf("MoodFor(%q) = %q, want %q", q, got, want)
		}
	}
}

func TestAskReturnsMood(t *testing.T) {
	var schema string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ResponseFormat struct {
				JSONSchema struct{ Schema json.RawMessage } `json:"json_schema"`
			} `json:"response_format"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		schema = string(req.ResponseFormat.JSONSchema.Schema)
		sse(w, `{"reply":"Big hug.","red":"off","green":"off","mood":"sad"}`)
	}))
	defer srv.Close()

	c := &Client{URL: srv.URL, Lights: []string{"red", "green"}, Moods: []string{"happy", "sad"}}
	a, err := c.Ask(context.Background(), "my exam went badly", "red=off green=off", nil)
	if err != nil || a.Mood != "sad" {
		t.Fatalf("mood %q, err %v", a.Mood, err)
	}
	if !strings.Contains(schema, `"mood":{"type":"string","enum":["none","happy","sad"]}`) {
		t.Errorf("schema %s", schema)
	}
}

func TestNegationLeavesItToTheModel(t *testing.T) {
	for _, q := range []string{"I'm not happy", "not feeling happy", "I don't feel sad", "please don't stop"} {
		if m, r := MoodFor(q), RuleFor(q); m != "" || r != nil {
			t.Errorf("%q: mood %q, lights %v, want neither", q, m, r)
		}
	}
	if m := MoodFor("not sad, I'm happy"); m != "happy" {
		t.Errorf("a later un-negated mood should still count, got %q", m)
	}
}
