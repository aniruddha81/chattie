// Package ai talks to a local LLM server through the OpenAI-compatible
// /v1/chat/completions endpoint (llama.cpp's llama-server, or Ollama).
// Answers come back as JSON constrained by a schema, so even a small model
// can only answer "on" or "off" per light.
package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode"
)

type Client struct {
	URL    string // e.g. http://127.0.0.1:8081
	Model  string // ignored by llama-server, required by Ollama
	Lights []string
}

type Answer struct {
	Reply  string
	Lights map[string]bool // state each light should end up in (true = on)
}

// Kept short on purpose: the Pi reads ~90 prompt tokens/s and llama-server
// cannot reuse this hybrid model's cache, so every token here costs on every question.
const systemPrompt = `You are Pi-AI, a friendly assistant in a chat app, running offline on a Raspberry Pi 5.
You control LEDs: %s. Each message starts with their state. Give each light's state after your reply: keep it unless the user wants a change.
Reply in one short sentence.`

// examples are few-shot turns: a 1.7B model copies examples far more
// reliably than it follows instructions. They assume the red/green LEDs.
// Obvious requests are handled by rules (RuleFor), so these cover the rest.
var examples = []map[string]string{
	{"role": "user", "content": "[lights: red=on green=on] it is too dark"},
	{"role": "assistant", "content": `{"reply":"All lights are on for you.","red":"on","green":"on"}`},
	{"role": "user", "content": "[lights: red=off green=on] make it red"},
	{"role": "assistant", "content": `{"reply":"Red it is!","red":"on","green":"off"}`},
	{"role": "user", "content": "[lights: red=on green=off] what is an operating system?"},
	{"role": "assistant", "content": `{"reply":"Software that manages the hardware and runs your programs.","red":"on","green":"off"}`},
}

// rules override the model for the obvious requests, so the demo's key
// commands work every time; the model still writes the reply and decides
// everything else. First match wins. They assume the red/green LEDs.
// shortcut: whole-word match, ignores negation ("not dark"); drop a rule if it misfires.
var rules = []struct {
	words []string
	set   map[string]bool
}{
	{[]string{"stop", "danger", "warning", "emergency"}, map[string]bool{"red": true, "green": false}},
	{[]string{"good night", "goodnight", "sleep", "bye", "goodbye"}, map[string]bool{"red": false, "green": false}},
	{[]string{"go", "safe", "all clear"}, map[string]bool{"red": false, "green": true}},
	{[]string{"dark", "darkness", "can't see", "cant see", "cannot see", "party", "lights on", "light up"}, map[string]bool{"red": true, "green": true}},
}

// RuleFor returns the light states of the first rule whose word or phrase
// appears as whole words in the question, or nil.
func RuleFor(question string) map[string]bool {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.ReplaceAll(question, "’", "'")) {
		if unicode.IsLetter(r) || r == '\'' {
			b.WriteRune(r)
		} else {
			b.WriteRune(' ')
		}
	}
	text := " " + strings.Join(strings.Fields(b.String()), " ") + " "
	for _, r := range rules {
		for _, w := range r.words {
			if strings.Contains(text, " "+w+" ") {
				return r.set
			}
		}
	}
	return nil
}

// Ask sends one question with the current light status, e.g. "red=on green=off".
// The answer streams in; onReply (may be nil) gets the reply text so far
// each time it grows, so the chat can show it while the model is writing.
func (c *Client) Ask(ctx context.Context, question, status string, onReply func(string)) (Answer, error) {
	// Written by hand to keep "reply" first: the grammar makes the model fill
	// properties in schema order, and a Go map would sort the lights before
	// the reply, so the states got picked before the model said what it does.
	// Reply first also lets the reply stream before the light fields arrive.
	props := `"reply":{"type":"string"}`
	required := `"reply"`
	for _, n := range c.Lights {
		props += fmt.Sprintf(`,%q:{"type":"string","enum":["on","off"]}`, n)
		required += fmt.Sprintf(`,%q`, n)
	}
	schema := json.RawMessage(`{"type":"object","properties":{` + props + `},"required":[` + required + `]}`)
	body := map[string]any{
		"model":       c.Model,
		"stream":      true,
		"temperature": 0, // same question, same answer: a demo must be repeatable
		"max_tokens":  120,
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "answer", "schema": schema},
		},
		"messages": append(append([]map[string]string{
			{"role": "system", "content": fmt.Sprintf(systemPrompt, strings.Join(c.Lights, ", "))},
		}, examples...), map[string]string{"role": "user", "content": "[lights: " + status + "] " + question}),
	}
	b, err := json.Marshal(body)
	if err != nil {
		return Answer{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return Answer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Answer{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return Answer{}, fmt.Errorf("llm http %d: %s", resp.StatusCode, data)
	}

	// Server-sent events: "data: {chunk}" lines, ending with "data: [DONE]".
	var content strings.Builder
	shown := ""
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
		if onReply != nil {
			if r := strings.TrimSpace(partialReply(content.String())); r != shown {
				shown = r
				onReply(r)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return Answer{}, err
	}

	var raw map[string]string
	if err := json.Unmarshal([]byte(content.String()), &raw); err != nil {
		// A reasoning model that ran out of tokens returns "" here: start llama-server with --reasoning-budget 0.
		return Answer{}, fmt.Errorf("bad model output %q: %w", content.String(), err)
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
	return a, nil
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
