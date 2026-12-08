package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/zolynski/voiceline-challenge/internal/notes"
)

func ptr(s string) *string { return &s }

func TestScore(t *testing.T) {
	var c evalCase
	err := json.Unmarshal([]byte(`{
		"recorded_at": "2026-12-08T10:00:00Z",
		"expect": {
			"language": "en",
			"contact_name": "Sarah Klein",
			"company": null,
			"next_steps": [{"due_date": "2026-12-14", "title_any": ["proposal"], "priority": "HIGH"}]
		}
	}`), &c)
	if err != nil {
		t.Fatal(err)
	}

	note := notes.VoiceNote{
		Language: "en", Summary: "x", Sentiment: notes.SentimentNeutral,
		Customer:  notes.Customer{ContactName: ptr("Dr. Sarah Klein"), Company: ptr("Contoso")},
		NextSteps: []notes.NextStep{{Title: "Send pilot proposal", DueDate: ptr("2026-12-15"), Priority: notes.PriorityHigh}},
	}
	got := map[string]bool{}
	for _, r := range score(c, note) {
		got[r.Name] = r.Pass
	}
	want := map[string]bool{
		"validation":             true,
		"language":               true,
		"contact_name":           true,
		"company":                false, // invented, expected null
		"next_steps.count":       true,
		"next_steps[0].found":    true,
		"next_steps[0].due_date": false,
		"next_steps[0].priority": true,
	}
	for name, pass := range want {
		if got[name] != pass {
			t.Errorf("%s: pass = %v, want %v", name, got[name], pass)
		}
	}
	if len(got) != len(want) {
		t.Errorf("checks = %v", got)
	}
}

// The golden cases must parse and use only known fields, or a typo would
// silently skip a check.
func TestCasesParse(t *testing.T) {
	files, _ := filepath.Glob("../../eval/cases/*.json")
	if len(files) == 0 {
		t.Fatal("no eval cases found")
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		var c evalCase
		if err := dec.Decode(&c); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
		}
		if c.Transcript == "" || c.RecordedAt.IsZero() {
			t.Errorf("%s: transcript and recorded_at are required", filepath.Base(f))
		}
	}
}
