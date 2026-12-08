package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zolynski/voiceline-challenge/internal/hubspot"
	"github.com/zolynski/voiceline-challenge/internal/notes"
	"github.com/zolynski/voiceline-challenge/internal/openai"
	"github.com/zolynski/voiceline-challenge/internal/pipeline"
)

type fakeAI struct {
	transcribed bool
	transcript  string
	note        notes.VoiceNote
	err         error
	gotDate     time.Time
}

func (f *fakeAI) Transcribe(_ context.Context, audio io.Reader, _ string) (string, error) {
	f.transcribed = true
	io.Copy(io.Discard, audio)
	return f.transcript, nil
}

func (f *fakeAI) Extract(_ context.Context, _ string, recordedAt time.Time) (notes.VoiceNote, openai.Usage, error) {
	f.gotDate = recordedAt
	return f.note, openai.Usage{InputTokens: 10, OutputTokens: 5}, f.err
}

func ptr(s string) *string { return &s }

func goodNote() notes.VoiceNote {
	return notes.VoiceNote{
		Language: "en", Summary: "Met Tom at Acme.", Sentiment: notes.SentimentPositive,
		Customer:  notes.Customer{ContactName: ptr("Tom"), Company: ptr("Acme")},
		NextSteps: []notes.NextStep{{Title: "Send quote", DueDate: ptr("2026-12-10"), Priority: notes.PriorityHigh}},
	}
}

func newServer(ai *fakeAI) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := &Handler{
		// The real HubSpot client without a token: dry-run, no network.
		Pipeline: &pipeline.Pipeline{Transcriber: ai, Extractor: ai, CRM: &hubspot.Client{}},
		Timeout:  5 * time.Second,
		DryRun:   true,
	}
	h.Routes(r)
	return r
}

func upload(t *testing.T, filename string, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if filename != "" {
		part, _ := w.CreateFormFile("audio", filename)
		part.Write([]byte("fake audio"))
	}
	for k, v := range fields {
		w.WriteField(k, v)
	}
	w.Close()
	req := httptest.NewRequest(http.MethodPost, "/voice-notes", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func TestCreateVoiceNote(t *testing.T) {
	ai := &fakeAI{transcript: "I met Tom at Acme...", note: goodNote()}
	rec := httptest.NewRecorder()
	newServer(ai).ServeHTTP(rec, upload(t, "note.m4a", map[string]string{
		"contact_id":  "501",
		"recorded_at": "2026-12-08T14:30:00+01:00",
	}))

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	var res pipeline.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Transcript != "I met Tom at Acme..." || res.Note.Summary != "Met Tom at Acme." {
		t.Errorf("result = %+v", res)
	}
	if res.CRM.Mode != "dry_run" || len(res.CRM.Requests) != 2 {
		t.Errorf("crm = %+v", res.CRM)
	}
	if want := time.Date(2026, 12, 8, 13, 30, 0, 0, time.UTC); !ai.gotDate.Equal(want) {
		t.Errorf("recorded_at passed to extractor = %v, want %v", ai.gotDate, want)
	}
}

func TestCreateVoiceNoteErrors(t *testing.T) {
	invalid := goodNote()
	invalid.NextSteps[0].DueDate = ptr("2026-01-01")

	tests := []struct {
		name      string
		ai        *fakeAI
		filename  string
		fields    map[string]string
		wantCode  int
		wantStage pipeline.Stage
	}{
		{"missing audio", &fakeAI{}, "", nil, http.StatusBadRequest, ""},
		{"unsupported format", &fakeAI{}, "note.txt", nil, http.StatusUnsupportedMediaType, ""},
		{"bad recorded_at", &fakeAI{}, "note.m4a", map[string]string{"recorded_at": "yesterday"}, http.StatusBadRequest, ""},
		{"extraction fails", &fakeAI{transcript: "x", err: errors.New("boom")}, "note.m4a", nil, http.StatusBadGateway, pipeline.StageExtract},
		{"extraction invalid", &fakeAI{transcript: "x", note: invalid}, "note.m4a", map[string]string{"recorded_at": "2026-12-08T10:00:00Z"}, http.StatusUnprocessableEntity, pipeline.StageValidate},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newServer(tt.ai).ServeHTTP(rec, upload(t, tt.filename, tt.fields))
			if rec.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d, body = %s", rec.Code, tt.wantCode, rec.Body)
			}
			var body errorResponse
			json.Unmarshal(rec.Body.Bytes(), &body)
			if body.Stage != tt.wantStage {
				t.Errorf("stage = %q, want %q", body.Stage, tt.wantStage)
			}
			if tt.wantStage == pipeline.StageValidate && (body.Result == nil || body.Result.Transcript != "x") {
				t.Errorf("validation failure should return the transcript and extraction, got %+v", body.Result)
			}
		})
	}
}

func TestHealth(t *testing.T) {
	rec := httptest.NewRecorder()
	newServer(&fakeAI{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"crm_mode":"dry_run"`)) {
		t.Errorf("status = %d, body = %s", rec.Code, rec.Body)
	}
}

func TestCreateVoiceNoteUnknownContact(t *testing.T) {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("nothing may be written for an unknown contact, got %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer hs.Close()

	gin.SetMode(gin.TestMode)
	ai := &fakeAI{transcript: "x", note: goodNote()}
	r := gin.New()
	(&Handler{
		Pipeline: &pipeline.Pipeline{Transcriber: ai, Extractor: ai, CRM: &hubspot.Client{Token: "pat-test", BaseURL: hs.URL}},
		Timeout:  5 * time.Second,
	}).Routes(r)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, upload(t, "note.m4a", map[string]string{"contact_id": "12345"}))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body)
	}
	var body errorResponse
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Stage != pipeline.StageContact || body.Result != nil {
		t.Errorf("body = %+v", body)
	}
	if ai.transcribed {
		t.Error("audio was transcribed although the contact does not exist")
	}
}
