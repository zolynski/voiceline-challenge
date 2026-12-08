// Package notes defines what the LLM extracts from a field rep's voice note:
// the Go type, the JSON schema sent to the model, and the validation that runs
// on every response before anything reaches the CRM.
package notes

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Sentiment string

const (
	SentimentPositive Sentiment = "positive"
	SentimentNeutral  Sentiment = "neutral"
	SentimentNegative Sentiment = "negative"
)

type Priority string

const (
	PriorityLow    Priority = "LOW"
	PriorityMedium Priority = "MEDIUM"
	PriorityHigh   Priority = "HIGH"
)

// VoiceNote is the structured result of one voice note. Free text (summary,
// key points, next-step titles) is in the speaker's language; keys and enum
// values are always English.
type VoiceNote struct {
	Language  string     `json:"language"`
	Summary   string     `json:"summary"`
	Customer  Customer   `json:"customer"`
	Sentiment Sentiment  `json:"sentiment"`
	KeyPoints []string   `json:"key_points"`
	NextSteps []NextStep `json:"next_steps"`
}

type Customer struct {
	ContactName *string `json:"contact_name"`
	Company     *string `json:"company"`
}

type NextStep struct {
	Title    string   `json:"title"`
	DueDate  *string  `json:"due_date"`
	Priority Priority `json:"priority"`
}

const dateLayout = "2006-01-02"

// Due parses DueDate. ok is false when the speaker gave no date.
func (s NextStep) Due() (t time.Time, ok bool) {
	if s.DueDate == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(dateLayout, *s.DueDate)
	return t, err == nil
}

// Schema is the strict JSON schema the extraction model must follow. Strict
// mode requires every property to be listed in required and
// additionalProperties to be false; optional values are nullable instead.
var Schema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["language", "summary", "customer", "sentiment", "key_points", "next_steps"],
  "properties": {
    "language": {
      "type": "string",
      "description": "ISO 639-1 code of the language the rep spoke, e.g. \"de\" or \"en\"."
    },
    "summary": {
      "type": "string",
      "description": "2-4 sentence summary of the customer interaction, in the rep's language."
    },
    "customer": {
      "type": "object",
      "additionalProperties": false,
      "required": ["contact_name", "company"],
      "properties": {
        "contact_name": {"type": ["string", "null"], "description": "Person the rep met, or null if not named."},
        "company": {"type": ["string", "null"], "description": "Customer company, or null if not named."}
      }
    },
    "sentiment": {
      "type": "string",
      "enum": ["positive", "neutral", "negative"],
      "description": "Outlook for the business with this customer after the interaction, not the customer's mood: positive = interest or progress toward a deal, neutral = routine visit or no change, negative = deal lost, complaint or churn risk."
    },
    "key_points": {
      "type": "array",
      "items": {"type": "string"},
      "description": "Facts worth keeping in the CRM: needs, objections, competitors, numbers. In the rep's language."
    },
    "next_steps": {
      "type": "array",
      "description": "Concrete follow-ups the rep committed to or should do. Empty if none.",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["title", "due_date", "priority"],
        "properties": {
          "title": {"type": "string", "description": "Short imperative task title, in the rep's language."},
          "due_date": {"type": ["string", "null"], "description": "YYYY-MM-DD, resolved against the recording date; null if no timing was mentioned."},
          "priority": {"type": "string", "enum": ["LOW", "MEDIUM", "HIGH"]}
        }
      }
    }
  }
}`)

// SystemPrompt instructs the extraction model. The recording date is passed
// separately so relative dates ("next Tuesday") resolve deterministically.
const SystemPrompt = `You turn transcripts of voice notes recorded by field sales and service reps into structured CRM data.

Rules:
- Only use information stated in the transcript. Never invent names, companies, dates or numbers; use null or an empty list instead.
- Write summary, key_points and next step titles in the same language the rep spoke. Keys and enum values stay English.
- Resolve relative dates ("tomorrow", "next Friday", "end of month") against the recording date given by the user message. Output YYYY-MM-DD.
- Sentiment rates the business outlook after the interaction, not how friendly the conversation was.
- Priority is HIGH when the rep signals urgency or a deadline within 3 days, LOW for nice-to-haves, MEDIUM otherwise.
- The summary is for a colleague who reads the CRM later: who, what happened, what matters.`

// UserPrompt builds the user message for one transcript.
func UserPrompt(transcript string, recordedAt time.Time) string {
	return fmt.Sprintf("Recording date: %s (%s)\n\nTranscript:\n%s",
		recordedAt.Format(dateLayout), recordedAt.Weekday(), transcript)
}

var languageCode = regexp.MustCompile(`^[a-z]{2}$`)

// Validate checks the rules a JSON schema cannot express, so a malformed or
// implausible extraction never reaches the CRM.
func (n VoiceNote) Validate(recordedAt time.Time) error {
	var errs []error
	if !languageCode.MatchString(n.Language) {
		errs = append(errs, fmt.Errorf("language %q is not an ISO 639-1 code", n.Language))
	}
	if strings.TrimSpace(n.Summary) == "" {
		errs = append(errs, errors.New("summary is empty"))
	}
	switch n.Sentiment {
	case SentimentPositive, SentimentNeutral, SentimentNegative:
	default:
		errs = append(errs, fmt.Errorf("sentiment %q is not allowed", n.Sentiment))
	}
	y, m, d := recordedAt.Date()
	recordedDay := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	for i, s := range n.NextSteps {
		if strings.TrimSpace(s.Title) == "" {
			errs = append(errs, fmt.Errorf("next_steps[%d]: title is empty", i))
		}
		switch s.Priority {
		case PriorityLow, PriorityMedium, PriorityHigh:
		default:
			errs = append(errs, fmt.Errorf("next_steps[%d]: priority %q is not allowed", i, s.Priority))
		}
		if s.DueDate == nil {
			continue
		}
		due, ok := s.Due()
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("next_steps[%d]: due_date %q is not YYYY-MM-DD", i, *s.DueDate))
		case due.Before(recordedDay):
			errs = append(errs, fmt.Errorf("next_steps[%d]: due_date %s is before the recording date", i, *s.DueDate))
		}
	}
	return errors.Join(errs...)
}
