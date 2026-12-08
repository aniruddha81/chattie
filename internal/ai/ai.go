// Package ai talks to a local LLM server through the OpenAI-compatible
// /v1/chat/completions endpoint (llama.cpp's llama-server, or Ollama).
// Answers come back as JSON constrained by a schema, so even a small model
// can only answer "on" or "off" per light and a known game mode.
package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"
)

type Client struct {
	URL    string // e.g. http://127.0.0.1:8081
	Model  string // ignored by llama-server, required by Ollama
	Lights []string
	Modes  []string // arena game modes Pi-AI may switch to; none = no game
	Moods  []string // moods Pi-AI may play as a light rhythm; none = no moods
}

type Answer struct {
	Reply  string
	Lights map[string]bool // state each light should end up in (true = on)
	Mode   string          // game mode to switch to, "" to keep the current one
	Mood   string          // mood rhythm to play on the lights, "" for none
}

// Kept short on purpose: the Pi reads ~90 prompt tokens/s and llama-server
// cannot reuse this hybrid model's cache, so every token here costs on every question.
const systemPrompt = `You are Pi-AI, a friendly assistant in a chat app, running offline on a Raspberry Pi 5.
You control LEDs: %s. Each message starts with their state. Give each light's state after your reply: keep it unless the user wants a change.
You also run the arena game. Its modes: %s. Set "mode" only if the user wants to change the game, else "keep".
If the user says how they feel, set "mood" to the closest of: %s, and the lights blink to it. Else "none".
Reply in one short sentence.`

// examples are few-shot turns: a 1.7B model copies examples far more
// reliably than it follows instructions. They assume the red/green/blue/yellow LEDs.
// Obvious requests are handled by rules (RuleFor, ModeFor), so these cover the rest.
var examples = []map[string]string{
	{"role": "user", "content": "[lights: red=on green=on blue=off yellow=on] it is too dark"},
	{"role": "assistant", "content": `{"reply":"All lights are on for you.","red":"on","green":"on","blue":"on","yellow":"on","mode":"keep","mood":"none"}`},
	{"role": "user", "content": "[lights: red=off green=on blue=on yellow=off] make it red"},
	{"role": "assistant", "content": `{"reply":"Red it is!","red":"on","green":"off","blue":"off","yellow":"off","mode":"keep","mood":"none"}`},
	{"role": "user", "content": "[lights: red=on green=off blue=off yellow=on] what is an operating system?"},
	{"role": "assistant", "content": `{"reply":"Software that manages the hardware and runs your programs.","red":"on","green":"off","blue":"off","yellow":"on","mode":"keep","mood":"none"}`},
	{"role": "user", "content": "[lights: red=off green=on blue=off yellow=off] my brother broke my phone on purpose"},
	{"role": "assistant", "content": `{"reply":"That is not fair at all, the lights are fuming with you.","red":"off","green":"on","blue":"off","yellow":"off","mode":"keep","mood":"angry"}`},
	{"role": "user", "content": "[lights: red=off green=off blue=off yellow=off] make the game crazy"},
	{"role": "assistant", "content": `{"reply":"Chaos mode is on, good luck out there!","red":"off","green":"off","blue":"off","yellow":"off","mode":"chaos","mood":"none"}`},
}

// rules override the model for the obvious requests, so the demo's key
// commands work every time; the model still writes the reply and decides
// everything else. First match wins. They assume the red/green/blue/yellow LEDs.
// Whole-word match; a negated phrase ("not dark") does not fire, see has.
// shortcut: misses negation more than two words back; drop a rule if it misfires.
var rules = []struct {
	words []string
	set   map[string]bool
}{
	{[]string{"stop", "danger", "warning", "emergency"}, only("red")},
	{[]string{"good night", "goodnight", "sleep", "bye", "goodbye"}, only()},
	{[]string{"go", "safe", "all clear"}, only("green")},
	{[]string{"dark", "darkness", "can't see", "cant see", "cannot see", "party", "lights on", "light up"}, only("red", "green", "blue", "yellow")},
}

// only turns the named lights on and every other light off.
func only(on ...string) map[string]bool {
	m := map[string]bool{"red": false, "green": false, "blue": false, "yellow": false}
	for _, n := range on {
		m[n] = true
	}
	return m
}

// modeRules work like rules, but only fire when the question is about the
// game, so "what is the speed of light" leaves the arena alone.
var (
	gameWords = []string{"mode", "game", "arena", "match", "round", "only"}
	modeRules = []struct {
		words []string
		mode  string
	}{
		{[]string{"chaos", "chaotic", "crazy", "insane"}, "chaos"},
		{[]string{"shotgun", "shotguns"}, "shotguns"},
		{[]string{"one shot", "one hit", "glass", "instant kill"}, "glass"},
		{[]string{"speed", "fast", "faster", "rush"}, "speed"},
		{[]string{"normal", "reset", "default"}, "normal"},
	}
)

// moodRules: words that name a mood outright, so it plays without waiting for the model.
var moodRules = []struct {
	words []string
	mood  string
}{
	{[]string{"happy", "glad", "joyful", "cheerful"}, "happy"},
	{[]string{"excited", "hyped", "thrilled", "can't wait"}, "excited"},
	{[]string{"in love", "love you", "crush"}, "love"},
	{[]string{"calm", "relaxed", "peaceful", "chill"}, "calm"},
	{[]string{"sad", "unhappy", "depressed", "crying", "heartbroken"}, "sad"},
	{[]string{"lonely", "alone"}, "lonely"},
	{[]string{"angry", "mad", "furious", "annoyed", "pissed", "hate", "punch"}, "angry"},
	{[]string{"scared", "afraid", "nervous", "anxious", "terrified"}, "scared"},
	{[]string{"sleepy", "tired", "exhausted"}, "sleepy"},
	{[]string{"bored", "boring"}, "bored"},
}

// words lowercases a question to " word word ... " so phrases match on
// whole words only ("go" does not match "goroutine").
func words(question string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.ReplaceAll(question, "’", "'")) {
		if unicode.IsLetter(r) || r == '\'' {
			b.WriteRune(r)
		} else {
			b.WriteRune(' ')
		}
	}
	return " " + strings.Join(strings.Fields(b.String()), " ") + " "
}

// has reports whether a phrase appears with no negation in the two words
// before it: "not happy" and "don't stop" leave the call to the model.
func has(text string, phrases []string) bool {
	for _, w := range phrases {
		for rest := text; ; {
			i := strings.Index(rest, " "+w+" ")
			if i < 0 {
				break
			}
			before := strings.Fields(rest[:i])
			if !slices.ContainsFunc(before[max(0, len(before)-2):], negation) {
				return true
			}
			rest = rest[i+1:]
		}
	}
	return false
}

func negation(word string) bool {
	switch word {
	case "not", "no", "never", "don't", "dont", "doesn't", "isn't", "isnt", "wasn't", "aren't", "ain't", "won't", "can't", "cannot", "hardly":
		return true
	}
	return false
}

// RuleFor returns the light states of the first rule whose word or phrase
// appears as whole words in the question, or nil.
func RuleFor(question string) map[string]bool {
	text := words(question)
	for _, r := range rules {
		if has(text, r.words) {
			return r.set
		}
	}
	return nil
}

// ModeFor returns the game mode a question clearly asks for, or "".
func ModeFor(question string) string {
	text := words(question)
	if !has(text, gameWords) {
		return ""
	}
	for _, r := range modeRules {
		if has(text, r.words) {
			return r.mode
		}
	}
	return ""
}

// MoodFor returns the mood a question names, or "".
func MoodFor(question string) string {
	text := words(question)
	for _, r := range moodRules {
		if has(text, r.words) {
			return r.mood
		}
	}
	return ""
}

// Ask sends one question with the current light status, e.g. "red=on green=off".
// The answer streams in; onReply (may be nil) gets the reply text so far
// each time it grows, so the chat can show it while the model is writing.
func (c *Client) Ask(ctx context.Context, question, status string, onReply func(string)) (Answer, error) {
	// Written by hand to keep "reply" first: the grammar makes the model fill
	// properties in schema order, and a Go map would sort the lights before
	// the reply, so the states got picked before the model said what it does.
	// Reply first also lets the reply stream before the other fields arrive.
	props := `"reply":{"type":"string"}`
	required := `"reply"`
	for _, n := range c.Lights {
		props += fmt.Sprintf(`,%q:{"type":"string","enum":["on","off"]}`, n)
		required += fmt.Sprintf(`,%q`, n)
	}
	modes := "none"
	if len(c.Modes) > 0 {
		enum, _ := json.Marshal(append([]string{"keep"}, c.Modes...))
		props += `,"mode":{"type":"string","enum":` + string(enum) + `}`
		required += `,"mode"`
		modes = strings.Join(c.Modes, ", ")
	}
	moods := "none"
	if len(c.Moods) > 0 {
		enum, _ := json.Marshal(append([]string{"none"}, c.Moods...))
		props += `,"mood":{"type":"string","enum":` + string(enum) + `}`
		required += `,"mood"`
		moods = strings.Join(c.Moods, ", ")
	}
	schema := json.RawMessage(`{"type":"object","properties":{` + props + `},"required":[` + required + `]}`)
	body := map[string]any{
		"model":       c.Model,
		"temperature": 0, // same question, same answer: a demo must be repeatable
		"max_tokens":  120,
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "answer", "schema": schema},
		},
		"messages": append(append([]map[string]string{
			{"role": "system", "content": fmt.Sprintf(systemPrompt, strings.Join(c.Lights, ", "), modes, moods)},
		}, examples...), map[string]string{"role": "user", "content": "[lights: " + status + "] " + question}),
	}

	shown := ""
	content, err := c.stream(ctx, body, func(sofar string) {
		if onReply == nil {
			return
		}
		if r := strings.TrimSpace(partialReply(sofar)); r != shown {
			shown = r
			onReply(r)
		}
	})
	if err != nil {
		return Answer{}, err
	}

	var raw map[string]string
	if err := json.Unmarshal([]byte(content), &raw); err != nil {
		// A reasoning model that ran out of tokens returns "" here: start llama-server with --reasoning-budget 0.
		return Answer{}, fmt.Errorf("bad model output %q: %w", content, err)
	}
	a := Answer{Reply: strings.TrimSpace(raw["reply"]), Lights: map[string]bool{}}
	for _, n := range c.Lights {
		if v, ok := raw[n]; ok {
			a.Lights[n] = v == "on"
		}
	}
	for n, on := range RuleFor(question) {
		a.Lights[n] = on
	}
	if m := raw["mode"]; m != "" && m != "keep" {
		a.Mode = m
	}
	if m := ModeFor(question); m != "" {
		a.Mode = m
	}
	if m := raw["mood"]; m != "" && m != "none" {
		a.Mood = m
	}
	if m := MoodFor(question); m != "" {
		a.Mood = m
	}
	return a, nil
}

const commentPrompt = `You are the hype commentator of Relay Rumble, a phone arena shooter played live in a classroom.
Answer with ONE short, punchy sentence of at most 16 words. Use the player names. No emojis, no hashtags, no quotes.`

// Comment returns one line of game commentary about event, e.g.
// "Rafi ended Nadia's 5-kill streak."
func (c *Client) Comment(ctx context.Context, event string) (string, error) {
	text, err := c.stream(ctx, map[string]any{
		"model":       c.Model,
		"temperature": 0.9, // commentary should not repeat itself
		"max_tokens":  60,
		// A JSON field, not free text: as free text LFM3 still writes its
		// reasoning and "</think>" before the line.
		"response_format": map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{"name": "line", "schema": json.RawMessage(
				`{"type":"object","properties":{"line":{"type":"string"}},"required":["line"]}`)},
		},
		"messages": []map[string]string{
			{"role": "system", "content": commentPrompt},
			{"role": "user", "content": event},
		},
	}, nil)
	if err != nil {
		return "", err
	}
	var out struct{ Line string }
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return "", fmt.Errorf("bad comment output %q: %w", text, err)
	}
	return strings.Trim(strings.TrimSpace(out.Line), `"`), nil
}

// stream posts a chat request with stream:true and returns the whole text.
// onText (may be nil) gets the text so far after every chunk.
func (c *Client) stream(ctx context.Context, body map[string]any, onText func(string)) (string, error) {
	body["stream"] = true
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return "", fmt.Errorf("llm http %d: %s", resp.StatusCode, data)
	}

	// Server-sent events: "data: {chunk}" lines, ending with "data: [DONE]".
	var content strings.Builder
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct{ Content string } `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil || len(chunk.Choices) == 0 {
			continue
		}
		content.WriteString(chunk.Choices[0].Delta.Content)
		if onText != nil {
			onText(content.String())
		}
	}
	return content.String(), sc.Err()
}

// partialReply decodes the "reply" string from JSON that is still being
// written, e.g. `{"reply":"Turning on the li` -> "Turning on the li".
func partialReply(raw string) string {
	_, rest, ok := strings.Cut(raw, `"reply"`)
	if !ok {
		return ""
	}
	if _, rest, ok = strings.Cut(rest, `"`); !ok { // opening quote after the colon
		return ""
	}
	for k := 0; k < len(rest); k++ { // stop at the closing quote, skipping escapes
		if rest[k] == '\\' {
			k++
		} else if rest[k] == '"' {
			rest = rest[:k]
			break
		}
	}
	// The tail may be a half-written escape such as `\u00`: drop up to 6 bytes until it decodes.
	for cut := 0; cut <= 6 && cut <= len(rest); cut++ {
		var s string
		if json.Unmarshal([]byte(`"`+rest[:len(rest)-cut]+`"`), &s) == nil {
			return s
		}
	}
	return ""
}
