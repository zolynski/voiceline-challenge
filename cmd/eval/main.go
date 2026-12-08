// Command eval runs the extraction step against golden transcripts in
// eval/cases and scores each field, so a prompt, schema or model change can
// be measured before it ships. It calls the real OpenAI API.
//
//	go run ./cmd/eval                      # default model
//	go run ./cmd/eval -model gpt-6.2-sol   # compare another model
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/zolynski/voiceline-challenge/internal/config"
	"github.com/zolynski/voiceline-challenge/internal/openai"
)

func main() {
	dir := flag.String("cases", "eval/cases", "directory of *.json eval cases")
	model := flag.String("model", "", "extraction model (default: OPENAI_EXTRACT_MODEL or the service default)")
	minRate := flag.Float64("min", 0.9, "fail if the overall check pass rate is below this")
	flag.Parse()

	if err := run(*dir, *model, *minRate); err != nil {
		fmt.Fprintln(os.Stderr, "eval:", err)
		os.Exit(1)
	}
}

func run(dir, model string, minRate float64) error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	if model != "" {
		cfg.OpenAIExtractModel = model
	}
	ai := &openai.Client{APIKey: cfg.OpenAIAPIKey, BaseURL: cfg.OpenAIBaseURL, ExtractModel: cfg.OpenAIExtractModel}

	cases, err := loadCases(dir)
	if err != nil {
		return err
	}
	fmt.Printf("model %s, %d cases\n\n", cfg.OpenAIExtractModel, len(cases))

	var (
		total, passed int
		byCheck       = map[string][2]int{} // check name → {passed, total}
		tokens        openai.Usage
	)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CASE\tPASSED\tLATENCY\tFAILED CHECKS")
	for _, c := range cases {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		start := time.Now()
		note, usage, err := ai.Extract(ctx, c.Transcript, c.RecordedAt)
		latency := time.Since(start)
		cancel()
		tokens.InputTokens += usage.InputTokens
		tokens.OutputTokens += usage.OutputTokens

		var results []checkResult
		if err != nil {
			results = []checkResult{{Name: "extract", Detail: err.Error()}}
		} else {
			results = score(c, note)
		}

		var failed []string
		ok := 0
		for _, r := range results {
			counts := byCheck[r.Name]
			counts[1]++
			if r.Pass {
				counts[0]++
				ok++
			} else {
				failed = append(failed, r.Name+": "+r.Detail)
			}
			byCheck[r.Name] = counts
		}
		total += len(results)
		passed += ok
		fmt.Fprintf(tw, "%s\t%d/%d\t%s\t%v\n", c.file, ok, len(results), latency.Round(10*time.Millisecond), failed)
	}
	tw.Flush()

	fmt.Println("\nPer check:")
	names := make([]string, 0, len(byCheck))
	for n := range byCheck {
		names = append(names, n)
	}
	sort.Strings(names)
	tw = tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, n := range names {
		fmt.Fprintf(tw, "  %s\t%d/%d\n", n, byCheck[n][0], byCheck[n][1])
	}
	tw.Flush()

	rate := float64(passed) / float64(total)
	fmt.Printf("\nOverall: %d/%d checks (%.0f%%), tokens in/out %d/%d\n", passed, total, rate*100, tokens.InputTokens, tokens.OutputTokens)
	if rate < minRate {
		return fmt.Errorf("pass rate %.0f%% is below the %.0f%% threshold", rate*100, minRate*100)
	}
	return nil
}

func loadCases(dir string) ([]evalCase, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no cases in %s", dir)
	}
	cases := make([]evalCase, 0, len(files))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var c evalCase
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		c.file = filepath.Base(f)
		cases = append(cases, c)
	}
	return cases, nil
}
