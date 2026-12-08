// Command server runs the voice note → HubSpot HTTP service.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zolynski/voiceline-challenge/internal/api"
	"github.com/zolynski/voiceline-challenge/internal/config"
	"github.com/zolynski/voiceline-challenge/internal/hubspot"
	"github.com/zolynski/voiceline-challenge/internal/openai"
	"github.com/zolynski/voiceline-challenge/internal/pipeline"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}

	httpClient := &http.Client{Timeout: cfg.RequestTimeout}
	ai := &openai.Client{
		APIKey:          cfg.OpenAIAPIKey,
		BaseURL:         cfg.OpenAIBaseURL,
		TranscribeModel: cfg.OpenAITranscribeModel,
		ExtractModel:    cfg.OpenAIExtractModel,
		HTTP:            httpClient,
	}
	crm := &hubspot.Client{Token: cfg.HubSpotToken, BaseURL: cfg.HubSpotBaseURL, HTTP: httpClient}
	if crm.DryRun() {
		slog.Warn("HUBSPOT_TOKEN is not set: running in dry-run mode, nothing is written to HubSpot")
	}

	h := &api.Handler{
		Pipeline: &pipeline.Pipeline{Transcriber: ai, Extractor: ai, CRM: crm},
		Timeout:  cfg.RequestTimeout,
		DryRun:   crm.DryRun(),
	}
	r := gin.Default()
	r.MaxMultipartMemory = 8 << 20
	h.Routes(r)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", srv.Addr, "transcribe_model", cfg.OpenAITranscribeModel, "extract_model", cfg.OpenAIExtractModel)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
