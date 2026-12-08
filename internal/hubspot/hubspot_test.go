package hubspot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zolynski/voiceline-challenge/internal/notes"
)

var recordedAt = time.Date(2026, 12, 8, 14, 30, 0, 0, time.UTC)

func ptr(s string) *string { return &s }

func sampleNote() notes.VoiceNote {
	return notes.VoiceNote{
		Language:  "en",
		Summary:   "Visited <Acme> & talked pricing.",
		Customer:  notes.Customer{ContactName: ptr("Tom Baker"), Company: ptr("Acme")},
		Sentiment: notes.SentimentPositive,
		KeyPoints: []string{"Wants 200 units"},
		NextSteps: []notes.NextStep{
			{Title: "Send quote", DueDate: ptr("2026-12-10"), Priority: notes.PriorityHigh},
			{Title: "Book demo", DueDate: nil, Priority: notes.PriorityMedium},
		},
	}
}

func TestBuildRequests(t *testing.T) {
	reqs := BuildRequests(sampleNote(), "raw transcript", "501", recordedAt)
	if len(reqs) != 3 {
		t.Fatalf("got %d requests, want note + 2 tasks", len(reqs))
	}

	note := reqs[0]
	if note.Path != "/crm/v3/objects/notes" || note.Body.Properties["hs_timestamp"] != "2026-12-08T14:30:00Z" {
		t.Errorf("note request = %+v", note)
	}
	body := note.Body.Properties["hs_note_body"]
	if !strings.Contains(body, "Visited &lt;Acme&gt; &amp; talked pricing.") {
		t.Errorf("note body is not HTML-escaped: %s", body)
	}
	if !strings.Contains(body, "Tom Baker (Acme)") || !strings.Contains(body, "raw transcript") {
		t.Errorf("note body misses customer or transcript: %s", body)
	}
	assertAssoc(t, note, "501", assocNoteToContact)

	quote, demo := reqs[1], reqs[2]
	if quote.Path != "/crm/v3/objects/tasks" || quote.Body.Properties["hs_task_subject"] != "Send quote" ||
		quote.Body.Properties["hs_task_priority"] != "HIGH" || quote.Body.Properties["hs_timestamp"] != "2026-12-10T09:00:00Z" {
		t.Errorf("quote task = %+v", quote.Body.Properties)
	}
	if demo.Body.Properties["hs_timestamp"] != "2026-12-09T09:00:00Z" {
		t.Errorf("task without a date should be due the next morning, got %s", demo.Body.Properties["hs_timestamp"])
	}
	assertAssoc(t, quote, "501", assocTaskToContact)
}

func TestBuildRequestsWithoutContact(t *testing.T) {
	for _, r := range BuildRequests(sampleNote(), "t", "", recordedAt) {
		if r.Body.Associations != nil {
			t.Errorf("%s has associations without a contact", r.Path)
		}
	}
}

func assertAssoc(t *testing.T, r Request, contactID string, typeID int) {
	t.Helper()
	if len(r.Body.Associations) != 1 {
		t.Fatalf("%s: associations = %+v", r.Path, r.Body.Associations)
	}
	a := r.Body.Associations[0]
	if a.To.ID != contactID || a.Types[0].TypeID != typeID || a.Types[0].Category != "HUBSPOT_DEFINED" {
		t.Errorf("%s: association = %+v", r.Path, a)
	}
}

func TestSyncDryRun(t *testing.T) {
	c := &Client{BaseURL: "http://must-not-be-called.invalid"}
	res, err := c.Sync(context.Background(), sampleNote(), "t", "501", recordedAt)
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != "dry_run" || len(res.Requests) != 3 || res.NoteID != "" {
		t.Errorf("result = %+v", res)
	}
}

func TestSyncLive(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pat-test" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		var body object
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		n := calls.Add(1)
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"id":"%d"}`, 100+n)
	}))
	defer srv.Close()

	c := &Client{Token: "pat-test", BaseURL: srv.URL}
	res, err := c.Sync(context.Background(), sampleNote(), "t", "501", recordedAt)
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != "live" || res.NoteID != "101" || len(res.TaskIDs) != 2 || res.TaskIDs[1] != "103" || res.Requests != nil {
		t.Errorf("result = %+v", res)
	}
}

func TestSyncPartialFailure(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"message":"Property values were not valid"}`))
			return
		}
		w.Write([]byte(`{"id":"1"}`))
	}))
	defer srv.Close()

	c := &Client{Token: "pat-test", BaseURL: srv.URL}
	res, err := c.Sync(context.Background(), sampleNote(), "t", "501", recordedAt)
	if err == nil || !strings.Contains(err.Error(), "request 2 of 3") || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("error = %v", err)
	}
	if res.NoteID != "1" {
		t.Errorf("the note written before the failure should be reported, got %+v", res)
	}
}

func TestCheckContact(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer pat-test" {
			t.Errorf("request = %s %s", r.Method, r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/crm/v3/objects/contacts/501":
			w.Write([]byte(`{"id":"501"}`))
		case "/crm/v3/objects/contacts/503":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := &Client{Token: "pat-test", BaseURL: srv.URL}

	if err := c.CheckContact(context.Background(), "501"); err != nil {
		t.Errorf("existing contact: %v", err)
	}
	if err := c.CheckContact(context.Background(), "12345"); !errors.Is(err, ErrContactNotFound) {
		t.Errorf("missing contact: err = %v, want ErrContactNotFound", err)
	}
	if err := c.CheckContact(context.Background(), "503"); err == nil || errors.Is(err, ErrContactNotFound) {
		t.Errorf("HubSpot outage must not look like a missing contact: err = %v", err)
	}
	if err := c.CheckContact(context.Background(), ""); err != nil {
		t.Errorf("no contact ID should pass: %v", err)
	}
	dry := &Client{BaseURL: "http://must-not-be-called.invalid"}
	if err := dry.CheckContact(context.Background(), "12345"); err != nil {
		t.Errorf("dry run should accept any ID: %v", err)
	}
}
