// Package openai is a minimal client for the two OpenAI calls the pipeline
// needs: speech-to-text and structured extraction via the Responses API.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/zolynski/voiceline-challenge/internal/notes"
)

type Client struct {
	APIKey          string
	BaseURL         string
	TranscribeModel string
	ExtractModel    string
	HTTP            *http.Client
}

// Usage is the token count of one extraction, kept so cost per note can be
// measured.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// APIError is a non-2xx response from OpenAI.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("openai: HTTP %d: %s", e.Status, e.Body)
}

// Transcribe sends the audio to the transcription endpoint and returns the
// text. The language is detected by the model.
func (c *Client) Transcribe(ctx context.Context, audio io.Reader, filename string) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.WriteField("model", c.TranscribeModel); err != nil {
		return "", err
	}
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(part, audio); err != nil {
		return "", fmt.Errorf("openai: reading audio: %w", err)
	}
	if err := w.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	var out struct {
		Text string `json:"text"`
	}
	if err := c.do(req, &out); err != nil {
		return "", err
	}
	if out.Text == "" {
		return "", errors.New("openai: transcription is empty")
	}
	return out.Text, nil
}

// Extract turns a transcript into a VoiceNote using Structured Outputs, so
// the response is guaranteed to parse against notes.Schema. Business rules
// the schema cannot express are checked by the caller with Validate.
func (c *Client) Extract(ctx context.Context, transcript string, recordedAt time.Time) (notes.VoiceNote, Usage, error) {
	payload := map[string]any{
		"model": c.ExtractModel,
		"input": []map[string]string{
			{"role": "system", "content": notes.SystemPrompt},
			{"role": "user", "content": notes.UserPrompt(transcript, recordedAt)},
		},
		"text": map[string]any{
			"format": map[string]any{
				"type":   "json_schema",
				"name":   "voice_note",
				"strict": true,
				"schema": notes.Schema,
			},
		},
	}
	buf, err := json.Marshal(payload)
	if err != nil {
		return notes.VoiceNote{}, Usage{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/responses", bytes.NewReader(buf))
	if err != nil {
		return notes.VoiceNote{}, Usage{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	var resp response
	if err := c.do(req, &resp); err != nil {
		return notes.VoiceNote{}, Usage{}, err
	}
	text, err := resp.outputText()
	if err != nil {
		return notes.VoiceNote{}, resp.Usage, err
	}
	var note notes.VoiceNote
	if err := json.Unmarshal([]byte(text), &note); err != nil {
		return notes.VoiceNote{}, resp.Usage, fmt.Errorf("openai: extraction is not valid JSON: %w", err)
	}
	return note, resp.Usage, nil
}

type response struct {
	Status string `json:"status"`
	Output []struct {
		Type    string `json:"type"`
		Content []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
		} `json:"content"`
	} `json:"output"`
	Usage Usage `json:"usage"`
}

func (r response) outputText() (string, error) {
	if r.Status != "" && r.Status != "completed" {
		return "", fmt.Errorf("openai: response status %q", r.Status)
	}
	for _, item := range r.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			switch part.Type {
			case "refusal":
				return "", fmt.Errorf("openai: model refused: %s", part.Refusal)
			case "output_text":
				return part.Text, nil
			}
		}
	}
	return "", errors.New("openai: response has no output text")
}

func (c *Client) do(req *http.Request, out any) error {
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("openai: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("openai: reading response: %w", err)
	}
	if res.StatusCode/100 != 2 {
		return &APIError{Status: res.StatusCode, Body: string(body)}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("openai: decoding response: %w", err)
	}
	return nil
}
