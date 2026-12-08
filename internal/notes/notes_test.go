package notes

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func ptr(s string) *string { return &s }

func validNote() VoiceNote {
	return VoiceNote{
		Language:  "de",
		Summary:   "Termin mit Frau Huber bei Bäckerei Huber.",
		Sentiment: SentimentPositive,
		NextSteps: []NextStep{{Title: "Angebot schicken", DueDate: ptr("2026-12-10"), Priority: PriorityHigh}},
	}
}

func TestValidate(t *testing.T) {
	recordedAt := time.Date(2026, 12, 8, 15, 0, 0, 0, time.FixedZone("CET", 3600))

	tests := []struct {
		name    string
		mutate  func(*VoiceNote)
		wantErr string
	}{
		{"valid", func(*VoiceNote) {}, ""},
		{"no due date is fine", func(n *VoiceNote) { n.NextSteps[0].DueDate = nil }, ""},
		{"due on recording day is fine", func(n *VoiceNote) { n.NextSteps[0].DueDate = ptr("2026-12-08") }, ""},
		{"bad language", func(n *VoiceNote) { n.Language = "German" }, "ISO 639-1"},
		{"empty summary", func(n *VoiceNote) { n.Summary = "  " }, "summary is empty"},
		{"bad sentiment", func(n *VoiceNote) { n.Sentiment = "happy" }, "sentiment"},
		{"bad priority", func(n *VoiceNote) { n.NextSteps[0].Priority = "URGENT" }, "priority"},
		{"bad date format", func(n *VoiceNote) { n.NextSteps[0].DueDate = ptr("10.12.2026") }, "not YYYY-MM-DD"},
		{"due in the past", func(n *VoiceNote) { n.NextSteps[0].DueDate = ptr("2026-12-07") }, "before the recording date"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := validNote()
			tt.mutate(&n)
			err := n.Validate(recordedAt)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want it to mention %q", err, tt.wantErr)
			}
		})
	}
}

// Strict Structured Outputs rejects schemas where an object property is not
// required or additionalProperties is not false. Catch that before OpenAI does.
func TestSchemaIsStrictCompatible(t *testing.T) {
	var root map[string]any
	if err := json.Unmarshal(Schema, &root); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	var walk func(path string, node map[string]any)
	walk = func(path string, node map[string]any) {
		if props, ok := node["properties"].(map[string]any); ok {
			if node["additionalProperties"] != false {
				t.Errorf("%s: additionalProperties must be false", path)
			}
			required := map[string]bool{}
			for _, r := range node["required"].([]any) {
				required[r.(string)] = true
			}
			for name, p := range props {
				if !required[name] {
					t.Errorf("%s.%s: not listed in required", path, name)
				}
				walk(path+"."+name, p.(map[string]any))
			}
		}
		if items, ok := node["items"].(map[string]any); ok {
			walk(path+"[]", items)
		}
	}
	walk("$", root)
}
