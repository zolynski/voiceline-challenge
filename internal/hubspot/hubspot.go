// Package hubspot writes an extracted voice note to HubSpot as one note plus
// one task per next step. Without a token it runs dry: it builds the same
// requests and returns them instead of sending them.
package hubspot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zolynski/voiceline-challenge/internal/notes"
)

// HubSpot-defined association type IDs, from the "Association type ID
// values" table in HubSpot's associations docs.
const (
	assocNoteToContact = 202
	assocTaskToContact = 204
)

type Client struct {
	Token   string
	BaseURL string
	HTTP    *http.Client
}

func (c *Client) DryRun() bool { return c.Token == "" }

// Request is one HubSpot API call, as sent or (in dry-run) as it would be.
type Request struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   object `json:"body"`
}

// Result reports what was written. In dry-run mode the IDs are empty and
// Requests holds the calls that would have been made.
type Result struct {
	Mode     string    `json:"mode"`
	NoteID   string    `json:"note_id,omitempty"`
	TaskIDs  []string  `json:"task_ids,omitempty"`
	Requests []Request `json:"requests,omitempty"`
}

type object struct {
	Properties   map[string]string `json:"properties"`
	Associations []association     `json:"associations,omitempty"`
}

type association struct {
	To struct {
		ID string `json:"id"`
	} `json:"to"`
	Types []associationType `json:"types"`
}

type associationType struct {
	Category string `json:"associationCategory"`
	TypeID   int    `json:"associationTypeId"`
}

// ErrContactNotFound means the contact ID sent with the request does not
// exist in the HubSpot account.
var ErrContactNotFound = errors.New("contact not found in HubSpot")

// CheckContact confirms the contact exists, so a wrong ID fails before any
// audio is transcribed or anything is written. In dry-run mode there is no
// token to check with, so any ID is accepted.
func (c *Client) CheckContact(ctx context.Context, contactID string) error {
	if c.DryRun() || contactID == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.BaseURL+"/crm/v3/objects/contacts/"+url.PathEscape(contactID), nil)
	if err != nil {
		return err
	}
	_, err = c.send(req)
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusBadRequest) {
		return fmt.Errorf("%w: %s", ErrContactNotFound, contactID)
	}
	if err != nil {
		return fmt.Errorf("hubspot: checking contact %s: %w", contactID, err)
	}
	return nil
}

// Sync writes the note and its follow-up tasks. contactID may be empty, in
// which case nothing is associated.
func (c *Client) Sync(ctx context.Context, n notes.VoiceNote, transcript, contactID string, recordedAt time.Time) (Result, error) {
	reqs := BuildRequests(n, transcript, contactID, recordedAt)
	if c.DryRun() {
		return Result{Mode: "dry_run", Requests: reqs}, nil
	}

	res := Result{Mode: "live"}
	for i, r := range reqs {
		id, err := c.create(ctx, r)
		if err != nil {
			// Earlier objects stay in HubSpot. The IDs written so far are
			// returned so the caller can report a partial sync.
			return res, fmt.Errorf("hubspot: request %d of %d (%s): %w", i+1, len(reqs), r.Path, err)
		}
		if i == 0 {
			res.NoteID = id
		} else {
			res.TaskIDs = append(res.TaskIDs, id)
		}
	}
	return res, nil
}

// BuildRequests maps a voice note to HubSpot create requests: the note first,
// then one task per next step.
func BuildRequests(n notes.VoiceNote, transcript, contactID string, recordedAt time.Time) []Request {
	reqs := []Request{{
		Method: http.MethodPost,
		Path:   "/crm/v3/objects/notes",
		Body: object{
			Properties: map[string]string{
				"hs_timestamp": recordedAt.UTC().Format(time.RFC3339),
				"hs_note_body": noteBody(n, transcript),
			},
			Associations: associate(contactID, assocNoteToContact),
		},
	}}
	for _, s := range n.NextSteps {
		reqs = append(reqs, Request{
			Method: http.MethodPost,
			Path:   "/crm/v3/objects/tasks",
			Body: object{
				Properties: map[string]string{
					"hs_timestamp":     taskDue(s, recordedAt).Format(time.RFC3339),
					"hs_task_subject":  s.Title,
					"hs_task_body":     "From voice note: " + n.Summary,
					"hs_task_status":   "NOT_STARTED",
					"hs_task_priority": string(s.Priority),
					"hs_task_type":     "TODO",
				},
				Associations: associate(contactID, assocTaskToContact),
			},
		})
	}
	return reqs
}

// taskDue is the step's due date at 09:00 UTC, or the next day when the
// speaker gave no timing: HubSpot requires a due date on every task.
func taskDue(s notes.NextStep, recordedAt time.Time) time.Time {
	day, ok := s.Due()
	if !ok {
		y, m, d := recordedAt.Date()
		day = time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC)
	}
	return day.Add(9 * time.Hour)
}

func associate(contactID string, typeID int) []association {
	if contactID == "" {
		return nil
	}
	a := association{Types: []associationType{{Category: "HUBSPOT_DEFINED", TypeID: typeID}}}
	a.To.ID = contactID
	return []association{a}
}

func noteBody(n notes.VoiceNote, transcript string) string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	esc := html.EscapeString

	p("<p><strong>Voice note</strong> (%s, sentiment: %s)</p>", esc(n.Language), esc(string(n.Sentiment)))
	p("<p>%s</p>", esc(n.Summary))
	if n.Customer.ContactName != nil || n.Customer.Company != nil {
		p("<p>Customer: %s</p>", esc(strings.TrimSpace(deref(n.Customer.ContactName)+" "+companySuffix(n.Customer.Company))))
	}
	if len(n.KeyPoints) > 0 {
		p("<p>Key points:</p><ul>")
		for _, k := range n.KeyPoints {
			p("<li>%s</li>", esc(k))
		}
		p("</ul>")
	}
	p("<p>Transcript:</p><blockquote>%s</blockquote>", esc(transcript))
	return b.String()
}

func companySuffix(company *string) string {
	if company == nil {
		return ""
	}
	return "(" + *company + ")"
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// APIError is a non-2xx response from HubSpot.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body) }

func (c *Client) create(ctx context.Context, r Request) (string, error) {
	buf, err := json.Marshal(r.Body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, c.BaseURL+r.Path, bytes.NewReader(buf))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	body, err := c.send(req)
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decoding response: %w", err)
	}
	return out.ID, nil
}

func (c *Client) send(req *http.Request) ([]byte, error) {
	req.Header.Set("Authorization", "Bearer "+c.Token)
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		return nil, &APIError{Status: res.StatusCode, Body: string(body)}
	}
	return body, nil
}
