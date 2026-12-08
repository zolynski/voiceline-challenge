// Package pipeline runs one voice note through contact check → transcribe →
// extract → validate → CRM sync. Each stage sits behind a small interface so the
// handler can be tested without network calls.
package pipeline

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/zolynski/voiceline-challenge/internal/hubspot"
	"github.com/zolynski/voiceline-challenge/internal/notes"
	"github.com/zolynski/voiceline-challenge/internal/openai"
)

type Transcriber interface {
	Transcribe(ctx context.Context, audio io.Reader, filename string) (string, error)
}

type Extractor interface {
	Extract(ctx context.Context, transcript string, recordedAt time.Time) (notes.VoiceNote, openai.Usage, error)
}

type CRM interface {
	CheckContact(ctx context.Context, contactID string) error
	Sync(ctx context.Context, n notes.VoiceNote, transcript, contactID string, recordedAt time.Time) (hubspot.Result, error)
}

type Pipeline struct {
	Transcriber Transcriber
	Extractor   Extractor
	CRM         CRM
}

type Input struct {
	Audio      io.Reader
	Filename   string
	ContactID  string
	RecordedAt time.Time
}

type Result struct {
	Transcript string          `json:"transcript"`
	Note       notes.VoiceNote `json:"note"`
	Usage      openai.Usage    `json:"usage"`
	CRM        hubspot.Result  `json:"crm"`
}

type Stage string

const (
	StageContact    Stage = "contact_check"
	StageTranscribe Stage = "transcribe"
	StageExtract    Stage = "extract"
	StageValidate   Stage = "validate"
	StageCRM        Stage = "crm_sync"
)

// Error says which stage failed. Run also returns the Result produced up to
// that point, so a failed CRM sync still yields the transcript and extraction.
type Error struct {
	Stage Stage
	Err   error
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %v", e.Stage, e.Err) }
func (e *Error) Unwrap() error { return e.Err }

func (p *Pipeline) Run(ctx context.Context, in Input) (Result, error) {
	var res Result

	// Checked first: a wrong contact ID should not cost a transcription.
	if err := p.CRM.CheckContact(ctx, in.ContactID); err != nil {
		return res, &Error{Stage: StageContact, Err: err}
	}

	transcript, err := p.Transcriber.Transcribe(ctx, in.Audio, in.Filename)
	if err != nil {
		return res, &Error{Stage: StageTranscribe, Err: err}
	}
	res.Transcript = transcript

	note, usage, err := p.Extractor.Extract(ctx, transcript, in.RecordedAt)
	res.Usage = usage
	if err != nil {
		return res, &Error{Stage: StageExtract, Err: err}
	}
	res.Note = note

	if err := note.Validate(in.RecordedAt); err != nil {
		return res, &Error{Stage: StageValidate, Err: err}
	}

	crm, err := p.CRM.Sync(ctx, note, transcript, in.ContactID, in.RecordedAt)
	res.CRM = crm
	if err != nil {
		return res, &Error{Stage: StageCRM, Err: err}
	}
	return res, nil
}
