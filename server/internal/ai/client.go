// Package ai is the only package that talks to a model. Everything Gemini-specific lives in
// gemini.go: model ids, token limits, response shapes. Callers ask for JSON or text and get
// back a plain result or an *httpx.Error.
//
// Two details worth knowing:
//
//  1. Structured outputs: the reply is constrained to our JSON Schema, so malformed JSON is
//     rare. Callers still validate — a schema-shaped answer can be wrong about the subject.
//  2. Refusals and cut-off answers are errors, never half-parsed.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/shaunmortal/AI-tutor/server/internal/httpx"
)

// Quality says how much capability a call needs, in terms of the work, not a model name.
//
//	High      the answer becomes stored data (a question's answer key, a curriculum):
//	          a wrong answer key marks a learner wrong for being right. The stronger model.
//	Standard  the answer is read by a person who can judge it, and is asked often
//	          (tutor explanations). The faster, cheaper model.
type Quality int

const (
	Standard Quality = iota
	High
)

const (
	defaultMaxTokens = 8000
	// A generation call that has not answered in 90 seconds is not going to.
	requestTimeout = 90 * time.Second
)

// Attachment is a file the model should look at alongside the prompt.
type Attachment struct {
	PDF       bool   // false means image
	MediaType string // image/png, image/jpeg, image/gif, image/webp (ignored for PDFs)
	Base64    string
	Label     string // shown just before the file, so the model can refer to it ("slide 4")
}

// Turn is an earlier message in a conversation, oldest first.
type Turn struct {
	Role    string `json:"role"` // "user" or "assistant"
	Content string `json:"content"`
}

type Request struct {
	System      string
	Prompt      string
	MaxTokens   int
	Quality     Quality
	History     []Turn
	Attachments []Attachment
	// Schema constrains the reply to JSON (any JSON-marshalable schema). Nil means free text.
	Schema any
}

type Usage struct {
	InputTokens  int64 `json:"inputTokens"`
	OutputTokens int64 `json:"outputTokens"`
}

type Response struct {
	Text  string
	Usage Usage
	Model string
}

type Client struct {
	gemini *gemini
	// fake, when set, answers instead of the API. Tests only; see NewFake.
	fake func(Request) (string, error)
}

// NewFake is a Client that never calls the API: fn answers every request with the text (or the
// JSON, for a Schema request) the model would have returned. For tests of AI-driven behaviour.
func NewFake(fn func(Request) (string, error)) *Client { return &Client{fake: fn} }

// Settings choose the model for each Quality, optionally overriding the defaults.
type Settings struct {
	GeminiKey     string
	HighModel     string // optional override
	StandardModel string // optional override
}

// New returns nil when there is no key: the server still starts, and only AI routes fail.
func New(s Settings) *Client {
	if s.GeminiKey == "" {
		return nil
	}
	m := map[Quality]string{High: geminiModels[High], Standard: geminiModels[Standard]}
	if s.HighModel != "" {
		m[High] = s.HighModel
	}
	if s.StandardModel != "" {
		m[Standard] = s.StandardModel
	}
	return &Client{gemini: &gemini{key: s.GeminiKey, http: &http.Client{Timeout: requestTimeout}, models: m}}
}

// JSON asks for a reply matching req.Schema and decodes it into out. Quality defaults
// to the caller's choice; most structured output becomes stored data, so pass High.
func (c *Client) JSON(ctx context.Context, req Request, out any) (Usage, error) {
	if req.Schema == nil {
		return Usage{}, errors.New("ai.JSON: Schema is required")
	}
	res, err := c.send(ctx, req)
	if err != nil {
		return Usage{}, err
	}
	if err := json.Unmarshal([]byte(res.Text), out); err != nil {
		return res.Usage, malformed("The model returned something that is not valid JSON.")
	}
	return res.Usage, nil
}

// Text asks for free text a person will read.
func (c *Client) Text(ctx context.Context, req Request) (Response, error) {
	req.Schema = nil
	return c.send(ctx, req)
}

func (c *Client) send(ctx context.Context, req Request) (Response, error) {
	if c == nil {
		return Response{}, httpx.E(http.StatusServiceUnavailable, "AI_UNAVAILABLE", "AI features are not configured on this server.")
	}
	if c.fake != nil {
		text, err := c.fake(req)
		return Response{Text: text, Model: "fake"}, err
	}
	return c.gemini.send(ctx, req)
}

func malformed(msg string) error {
	return httpx.E(http.StatusServiceUnavailable, "AI_MALFORMED", msg)
}
