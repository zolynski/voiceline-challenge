package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{APIKey: "test-key", BaseURL: srv.URL, TranscribeModel: "gpt-transcribe", ExtractModel: "gpt-6-luna"}
}

func TestTranscribe(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.FormValue("model"); got != "gpt-transcribe" {
			t.Errorf("model = %q", got)
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			t.Fatalf("no file part: %v", err)
		}
		audio, _ := io.ReadAll(f)
		if hdr.Filename != "note.m4a" || string(audio) != "AUDIO" {
			t.Errorf("file = %s %q", hdr.Filename, audio)
		}
		w.Write([]byte(`{"text":"Hallo, hier ist Anna."}`))
	})

	got, err := c.Transcribe(context.Background(), strings.NewReader("AUDIO"), "note.m4a")
	if err != nil {
		t.Fatal(err)
	}
	if got != "Hallo, hier ist Anna." {
		t.Errorf("transcript = %q", got)
	}
}

func TestExtract(t *testing.T) {
	note := `{"language":"en","summary":"Met Tom.","customer":{"contact_name":"Tom","company":null},"sentiment":"neutral","key_points":[],"next_steps":[]}`
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var req struct {
			Model string `json:"model"`
			Input []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"input"`
			Text struct {
				Format struct {
					Type   string          `json:"type"`
					Strict bool            `json:"strict"`
					Schema json.RawMessage `json:"schema"`
				} `json:"format"`
			} `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Model != "gpt-6-luna" || req.Text.Format.Type != "json_schema" || !req.Text.Format.Strict || len(req.Text.Format.Schema) == 0 {
			t.Errorf("request does not ask for strict structured output: %+v", req)
		}
		if len(req.Input) != 2 || !strings.Contains(req.Input[1].Content, "2026-12-08 (Tuesday)") {
			t.Errorf("user prompt lacks the recording date: %+v", req.Input)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"status": "completed",
			"output": []any{
				map[string]any{"type": "reasoning"},
				map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": note}}},
			},
			"usage": map[string]int{"input_tokens": 300, "output_tokens": 40},
		})
	})

	got, usage, err := c.Extract(context.Background(), "I met Tom.", time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got.Summary != "Met Tom." || got.Customer.ContactName == nil || *got.Customer.ContactName != "Tom" || got.Customer.Company != nil {
		t.Errorf("note = %+v", got)
	}
	if usage.InputTokens != 300 || usage.OutputTokens != 40 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestExtractErrors(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"refusal", 200, `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"no"}]}]}`, "refused"},
		{"incomplete", 200, `{"status":"incomplete","output":[]}`, `status "incomplete"`},
		{"no message", 200, `{"status":"completed","output":[]}`, "no output text"},
		{"api error", 429, `{"error":{"message":"rate limited"}}`, "HTTP 429"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body))
			})
			_, _, err := c.Extract(context.Background(), "x", time.Now())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
