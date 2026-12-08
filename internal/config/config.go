// Package config reads the service configuration from the environment.
package config

import (
	"errors"
	"os"
	"time"
)

type Config struct {
	Port string

	OpenAIAPIKey          string
	OpenAIBaseURL         string
	OpenAITranscribeModel string
	OpenAIExtractModel    string

	// HubSpotToken is optional: without it the service runs in dry-run mode
	// and returns the HubSpot requests it would have sent.
	HubSpotToken   string
	HubSpotBaseURL string

	RequestTimeout time.Duration
}

func FromEnv() (Config, error) {
	c := Config{
		Port:                  getenv("PORT", "8080"),
		OpenAIAPIKey:          os.Getenv("OPENAI_API_KEY"),
		OpenAIBaseURL:         getenv("OPENAI_BASE_URL", "https://api.openai.com/v1"),
		OpenAITranscribeModel: getenv("OPENAI_TRANSCRIBE_MODEL", "gpt-transcribe"),
		OpenAIExtractModel:    getenv("OPENAI_EXTRACT_MODEL", "gpt-6-luna"),
		HubSpotToken:          os.Getenv("HUBSPOT_TOKEN"),
		HubSpotBaseURL:        getenv("HUBSPOT_BASE_URL", "https://api.hubapi.com"),
		RequestTimeout:        2 * time.Minute,
	}
	if c.OpenAIAPIKey == "" {
		return c, errors.New("OPENAI_API_KEY is not set (see .env.example)")
	}
	return c, nil
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
