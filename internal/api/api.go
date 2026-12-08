// Package api exposes the pipeline over HTTP with Gin.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zolynski/voiceline-challenge/internal/hubspot"
	"github.com/zolynski/voiceline-challenge/internal/pipeline"
)

// MaxAudioBytes is OpenAI's upload limit for transcription.
const MaxAudioBytes = 25 << 20

var audioExtensions = map[string]bool{
	".flac": true, ".m4a": true, ".mp3": true, ".mp4": true, ".mpeg": true,
	".mpga": true, ".ogg": true, ".wav": true, ".webm": true,
}

type Runner interface {
	Run(ctx context.Context, in pipeline.Input) (pipeline.Result, error)
}

type Handler struct {
	Pipeline Runner
	Timeout  time.Duration
	DryRun   bool
}

func (h *Handler) Routes(r *gin.Engine) {
	r.GET("/healthz", h.health)
	r.POST("/voice-notes", h.createVoiceNote)
}

func (h *Handler) health(c *gin.Context) {
	mode := "live"
	if h.DryRun {
		mode = "dry_run"
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "crm_mode": mode})
}

type errorResponse struct {
	Error  string           `json:"error"`
	Stage  pipeline.Stage   `json:"stage,omitempty"`
	Result *pipeline.Result `json:"result,omitempty"`
}

// createVoiceNote accepts multipart form data:
//   - audio (file, required)
//   - contact_id (HubSpot contact ID, optional)
//   - recorded_at (RFC 3339, optional; defaults to now). A mobile client that
//     uploads later should send when the note was recorded, so relative dates
//     like "tomorrow" resolve correctly.
func (h *Handler) createVoiceNote(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxAudioBytes+1<<20)

	file, err := c.FormFile("audio")
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, errorResponse{Error: "audio is larger than 25 MB"})
			return
		}
		c.JSON(http.StatusBadRequest, errorResponse{Error: "multipart field 'audio' is required"})
		return
	}
	if file.Size > MaxAudioBytes {
		c.JSON(http.StatusRequestEntityTooLarge, errorResponse{Error: "audio is larger than 25 MB"})
		return
	}
	ext := strings.ToLower(filepath.Ext(file.Filename))
	if !audioExtensions[ext] {
		c.JSON(http.StatusUnsupportedMediaType, errorResponse{Error: "unsupported audio format " + ext})
		return
	}

	recordedAt := time.Now()
	if v := c.PostForm("recorded_at"); v != "" {
		recordedAt, err = time.Parse(time.RFC3339, v)
		if err != nil {
			c.JSON(http.StatusBadRequest, errorResponse{Error: "recorded_at must be RFC 3339, e.g. 2026-12-08T14:30:00+01:00"})
			return
		}
	}

	audio, err := file.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, errorResponse{Error: "cannot read audio"})
		return
	}
	defer audio.Close()

	ctx, cancel := context.WithTimeout(c.Request.Context(), h.Timeout)
	defer cancel()

	res, err := h.Pipeline.Run(ctx, pipeline.Input{
		Audio:      audio,
		Filename:   filepath.Base(file.Filename),
		ContactID:  strings.TrimSpace(c.PostForm("contact_id")),
		RecordedAt: recordedAt,
	})
	if err != nil {
		h.fail(c, res, err)
		return
	}
	c.JSON(http.StatusCreated, res)
}

func (h *Handler) fail(c *gin.Context, res pipeline.Result, err error) {
	var pe *pipeline.Error
	if !errors.As(err, &pe) {
		slog.Error("voice note failed", "err", err)
		c.JSON(http.StatusInternalServerError, errorResponse{Error: "internal error"})
		return
	}
	slog.Error("voice note failed", "stage", pe.Stage, "err", pe.Err)

	status := http.StatusBadGateway
	switch {
	case errors.Is(err, hubspot.ErrContactNotFound):
		status = http.StatusBadRequest
	case errors.Is(err, context.DeadlineExceeded):
		status = http.StatusGatewayTimeout
	case pe.Stage == pipeline.StageValidate:
		status = http.StatusUnprocessableEntity
	}
	body := errorResponse{Error: pe.Err.Error(), Stage: pe.Stage}
	if res.Transcript != "" {
		body.Result = &res
	}
	c.JSON(status, body)
}
