package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/zolynski/voiceline-challenge/internal/notes"
)

type evalCase struct {
	file       string
	Name       string    `json:"name"`
	RecordedAt time.Time `json:"recorded_at"`
	Transcript string    `json:"transcript"`
	Expect     expect    `json:"expect"`
}

// expect lists what a correct extraction must contain. A field left out is
// not checked. For contact_name and company, null means "must be null": the
// model must not invent a name; a string must appear (case-insensitive) in
// the extracted value.
type expect struct {
	Language     string          `json:"language"`
	Sentiment    string          `json:"sentiment"`
	ContactName  json.RawMessage `json:"contact_name"`
	Company      json.RawMessage `json:"company"`
	NextSteps    *[]expectedStep `json:"next_steps"`
	SummaryAny   []string        `json:"summary_any"`
	KeyPointsAny []string        `json:"key_points_any"`
}

type expectedStep struct {
	DueDate  json.RawMessage `json:"due_date"`
	TitleAny []string        `json:"title_any"`
	Priority string          `json:"priority"`
}

type checkResult struct {
	Name   string
	Pass   bool
	Detail string
}

func score(c evalCase, n notes.VoiceNote) []checkResult {
	var rs []checkResult
	add := func(name string, pass bool, format string, args ...any) {
		rs = append(rs, checkResult{Name: name, Pass: pass, Detail: fmt.Sprintf(format, args...)})
	}
	e := c.Expect

	err := n.Validate(c.RecordedAt)
	add("validation", err == nil, "%v", err)

	if e.Language != "" {
		add("language", n.Language == e.Language, "got %q", n.Language)
	}
	if e.Sentiment != "" {
		add("sentiment", string(n.Sentiment) == e.Sentiment, "got %q", n.Sentiment)
	}
	if e.ContactName != nil {
		pass, detail := matchNullable(e.ContactName, n.Customer.ContactName)
		add("contact_name", pass, "%s", detail)
	}
	if e.Company != nil {
		pass, detail := matchNullable(e.Company, n.Customer.Company)
		add("company", pass, "%s", detail)
	}
	if e.SummaryAny != nil {
		add("summary", containsAny(n.Summary, e.SummaryAny), "none of %v in summary", e.SummaryAny)
	}
	if e.KeyPointsAny != nil {
		add("key_points", containsAny(strings.Join(n.KeyPoints, "\n"), e.KeyPointsAny), "none of %v in key points", e.KeyPointsAny)
	}
	if e.NextSteps != nil {
		rs = append(rs, scoreSteps(*e.NextSteps, n.NextSteps)...)
	}
	return rs
}

// scoreSteps checks the number of next steps, then matches each expected step
// to a distinct extracted one by title keyword and due date.
func scoreSteps(want []expectedStep, got []notes.NextStep) []checkResult {
	rs := []checkResult{{
		Name:   "next_steps.count",
		Pass:   len(got) == len(want),
		Detail: fmt.Sprintf("got %d, want %d", len(got), len(want)),
	}}
	used := make([]bool, len(got))
	for i, w := range want {
		match := -1
		for j, g := range got {
			if !used[j] && containsAny(g.Title, w.TitleAny) {
				match = j
				break
			}
		}
		name := fmt.Sprintf("next_steps[%d]", i)
		if match < 0 {
			rs = append(rs, checkResult{Name: name + ".found", Detail: fmt.Sprintf("no step titled like %v", w.TitleAny)})
			continue
		}
		used[match] = true
		g := got[match]
		rs = append(rs, checkResult{Name: name + ".found", Pass: true})
		if w.DueDate != nil {
			pass, detail := matchExact(w.DueDate, g.DueDate)
			rs = append(rs, checkResult{Name: name + ".due_date", Pass: pass, Detail: detail})
		}
		if w.Priority != "" {
			rs = append(rs, checkResult{Name: name + ".priority", Pass: string(g.Priority) == w.Priority, Detail: fmt.Sprintf("got %s", g.Priority)})
		}
	}
	return rs
}

func matchNullable(want json.RawMessage, got *string) (bool, string) {
	var w *string
	json.Unmarshal(want, &w)
	switch {
	case w == nil && got == nil:
		return true, ""
	case w == nil:
		return false, fmt.Sprintf("invented %q", *got)
	case got == nil:
		return false, fmt.Sprintf("got null, want %q", *w)
	default:
		return strings.Contains(strings.ToLower(*got), strings.ToLower(*w)), fmt.Sprintf("got %q, want %q", *got, *w)
	}
}

func matchExact(want json.RawMessage, got *string) (bool, string) {
	var w *string
	json.Unmarshal(want, &w)
	switch {
	case w == nil && got == nil:
		return true, ""
	case w == nil:
		return false, fmt.Sprintf("got %s, want null", *got)
	case got == nil:
		return false, fmt.Sprintf("got null, want %s", *w)
	default:
		return *got == *w, fmt.Sprintf("got %s, want %s", *got, *w)
	}
}

func containsAny(s string, terms []string) bool {
	s = strings.ToLower(s)
	for _, t := range terms {
		if strings.Contains(s, strings.ToLower(t)) {
			return true
		}
	}
	return false
}
