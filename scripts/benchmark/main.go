// Command benchmark measures the CLI against a deterministic loopback service.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"time"
)

const (
	fixtureRule    = "benchmark-flag"
	retryAfter     = "1"
	rateLimitError = "benchmark service concurrency limit"
)

type counts struct {
	HTTP        int `json:"http_requests"`
	Bytes       int `json:"request_bytes"`
	Localize    int `json:"localize_requests"`
	Peak        int `json:"peak_concurrency"`
	RateLimited int `json:"http_429"`
	Retries     int `json:"retry_requests"`
}

type meter struct {
	mu          sync.Mutex
	delay       time.Duration
	maxInFlight int
	active      int
	counts      counts
}

func (m *meter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read request", http.StatusBadRequest)
		return
	}
	var request struct {
		State     struct{ Kind, Source string }
		Questions map[string]json.RawMessage
	}
	if err := json.Unmarshal(data, &request); err != nil {
		http.Error(w, "decode request", http.StatusBadRequest)
		return
	}
	region := request.State.Kind == "region"
	m.mu.Lock()
	m.counts.HTTP++
	m.counts.Bytes += len(data)
	if region {
		m.counts.Localize++
	}
	if r.Header.Get("X-Jevlint-Retry-Count") != "" {
		m.counts.Retries++
	}
	// Count the arriving request even if it is rejected immediately.
	m.counts.Peak = max(m.counts.Peak, m.active+1)
	if m.maxInFlight > 0 && m.active >= m.maxInFlight {
		m.counts.RateLimited++
		m.mu.Unlock()
		w.Header().Set("Retry-After", retryAfter)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		if err := json.NewEncoder(w).Encode(map[string]string{"error": rateLimitError}); err != nil {
			log.Printf("write benchmark response: %v", err)
		}
		return
	}
	m.active++
	m.mu.Unlock()
	time.Sleep(m.delay)
	type answer struct {
		Type       string  `json:"type"`
		Choice     string  `json:"choice"`
		Confidence float64 `json:"confidence"`
	}
	answers := make(map[string]answer, len(request.Questions))
	for id := range request.Questions {
		choice := "pass"
		if id == fixtureRule && (!region || request.State.Source == "Flag bool") {
			choice = "fail"
		}
		answers[id] = answer{"choice", choice, 0.99}
	}
	m.mu.Lock()
	m.active--
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"answers": answers}); err != nil {
		log.Printf("write benchmark response: %v", err)
	}
}

type report struct {
	ScannedFiles int                                `json:"scannedFiles"`
	CodeUnits    int                                `json:"codeUnits"`
	Evaluations  int                                `json:"evaluations"`
	Cache        struct{ Hits, Misses, Writes int } `json:"cache"`
	Findings     []json.RawMessage                  `json:"findings"`
}

type sample struct {
	*report
	counts
	Target      string  `json:"target"`
	Mode        string  `json:"mode"`
	Concurrency int     `json:"concurrency"`
	WallSeconds float64 `json:"wall_seconds"`
	ExitCode    int     `json:"exit_code"`
	Failures    int     `json:"check_failures"`
}

type benchmark struct {
	binary, endpoint string
	meter            *meter
}

func (b benchmark) check(dir, target, cache string, concurrency, wantExit int, mode string) (sample, error) {
	b.meter.mu.Lock()
	b.meter.counts = counts{}
	b.meter.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.binary, "check", "--format", "json", "--concurrency", fmt.Sprint(concurrency), target)
	cmd.Dir = dir
	// No inherited credentials, endpoint overrides, or HTTP proxy settings.
	cmd.Env = []string{"HOME=" + cache, "XDG_CACHE_HOME=" + cache, "LOCALAPPDATA=" + cache,
		"JEVLINT_PROVIDER=typesafe", "TYPESAFE_API_KEY=apikey-benchmark", "TYPESAFE_ENDPOINT=" + b.endpoint}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	start := time.Now()
	output, err := cmd.Output()
	elapsed := time.Since(start).Seconds()
	if ctx.Err() != nil {
		return sample{}, ctx.Err()
	}
	if cmd.ProcessState == nil {
		return sample{}, fmt.Errorf("start check: %w", err)
	}
	result := sample{Target: target, Mode: mode, Concurrency: concurrency, WallSeconds: elapsed, ExitCode: cmd.ProcessState.ExitCode()}
	b.meter.mu.Lock()
	result.counts = b.meter.counts
	b.meter.mu.Unlock()
	switch {
	case result.ExitCode == wantExit:
		if err := json.Unmarshal(output, &result.report); err != nil {
			return sample{}, err
		}
	case mode == "limited-cold" && result.ExitCode == 2 && result.RateLimited > 0 && bytes.Contains(stderr.Bytes(), []byte(rateLimitError)):
		// The CLI stops on a service error and has no JSON report in this case.
		result.Failures = 1
	default:
		return sample{}, fmt.Errorf("expected exit %d, got %v: %s", wantExit, err, stderr.String())
	}
	if result.Peak > concurrency {
		return sample{}, fmt.Errorf("exceeded concurrency %d", concurrency)
	}
	return result, json.NewEncoder(os.Stdout).Encode(result)
}

func (b benchmark) measure(dir, target, cache string, concurrency, wantExit int) (sample, error) {
	cold, err := b.check(dir, target, cache, concurrency, wantExit, "cold")
	if err != nil {
		return sample{}, fmt.Errorf("%s cold: %w", target, err)
	}
	warm, err := b.check(dir, target, cache, concurrency, wantExit, "warm")
	if err != nil {
		return sample{}, fmt.Errorf("%s warm: %w", target, err)
	}
	if cold.HTTP == 0 || warm.HTTP != 0 || warm.Cache.Hits != cold.HTTP {
		return sample{}, fmt.Errorf("%s: expected network requests only on the cold run", target)
	}
	warm.Cache = cold.Cache
	if !reflect.DeepEqual(cold.report, warm.report) {
		return sample{}, fmt.Errorf("%s: warm report differs", target)
	}
	return cold, nil
}

func writeFixture(dir string) error {
	if err := os.WriteFile(filepath.Join(dir, "flags.go"), []byte("package fixture\n\ntype Flags struct {\n Flag bool\n IsReady bool\n}\n"), 0600); err != nil {
		return err
	}
	cfg := fmt.Sprintf(`{"languages":{"go":{}},"rules":[{"id":%q,"description":"Flag fields need clear names.","severity":"warning","kinds":["type"],"localize":["field"]}]}`, fixtureRule)
	return os.WriteFile(filepath.Join(dir, ".jevlint.json"), []byte(cfg), 0600)
}

func run(root string, delay time.Duration, maxInFlight int) error {
	root, err := resolveRoot(root)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "jevlint-benchmark-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	binary, err := buildCLI(work)
	if err != nil {
		return err
	}
	settings := map[string]any{"go": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH, "delay_ms": delay.Milliseconds(), "max_in_flight": maxInFlight}
	if maxInFlight > 0 {
		settings["retry_after_seconds"] = retryAfter
	}
	if err := json.NewEncoder(os.Stdout).Encode(settings); err != nil {
		return err
	}
	if maxInFlight > 0 {
		return measureLimited(binary, root, work, delay, maxInFlight)
	}
	m := &meter{delay: delay}
	server := httptest.NewServer(m)
	defer server.Close()
	b := benchmark{binary: binary, endpoint: server.URL + "/v1/systemone", meter: m}
	if err := b.measureInternal(root, work); err != nil {
		return err
	}
	return b.checkLocalization(work)
}

// resolveRoot returns the checkout to lint.
func resolveRoot(root string) (string, error) {
	if root == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		root = cwd
	}
	return filepath.Abs(root)
}

// buildCLI builds the CLI into the work directory and returns its path.
func buildCLI(work string) (string, error) {
	binary := filepath.Join(work, "jevlint")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		return "", err
	}
	build := exec.Command(goTool, "build", "-o", binary, "./cmd/jevlint")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		return "", fmt.Errorf("build CLI: %w", err)
	}
	return binary, nil
}

// measureInternal measures the internal/ scan at each concurrency.
func (b benchmark) measureInternal(root, work string) error {
	var baseline sample
	for _, concurrency := range []int{4, 8, 16} {
		result, err := b.measure(root, "internal", filepath.Join(work, fmt.Sprintf("cache-%d", concurrency)), concurrency, 0)
		if err != nil {
			return err
		}
		if result.Localize != 0 {
			return fmt.Errorf("internal: expected only primary requests")
		}
		if concurrency != 4 && (!reflect.DeepEqual(result.report, baseline.report) || result.HTTP != baseline.HTTP || result.Bytes != baseline.Bytes) {
			return fmt.Errorf("internal: request or evaluation counts changed with concurrency")
		}
		baseline = result
	}
	return nil
}

// measureLimited uses a fresh server and cold cache for each setting.
func measureLimited(binary, root, work string, delay time.Duration, maxInFlight int) error {
	for _, concurrency := range []int{4, 8, 16} {
		m := &meter{delay: delay, maxInFlight: maxInFlight}
		server := httptest.NewServer(m)
		b := benchmark{binary: binary, endpoint: server.URL + "/v1/systemone", meter: m}
		result, err := b.check(root, "internal", filepath.Join(work, fmt.Sprintf("cache-%d", concurrency)), concurrency, 0, "limited-cold")
		server.Close()
		if err != nil {
			return err
		}
		if concurrency <= maxInFlight && (result.RateLimited != 0 || result.Retries != 0) {
			return fmt.Errorf("unexpected rate limiting at concurrency %d (service limit: %d)", concurrency, maxInFlight)
		}
	}
	return nil
}

func (b benchmark) checkLocalization(work string) error {
	if err := writeFixture(work); err != nil {
		return err
	}
	result, err := b.measure(work, "flags.go", filepath.Join(work, "cache-localize"), 4, 1)
	if err != nil {
		return err
	}
	if result.HTTP != 3 || result.Localize != 2 {
		return fmt.Errorf("flags.go: expected 1 primary and 2 localization requests")
	}
	var finding struct{ Locations []struct{ Source string } }
	if len(result.Findings) != 1 || json.Unmarshal(result.Findings[0], &finding) != nil || len(finding.Locations) != 1 || finding.Locations[0].Source != "Flag bool" {
		return fmt.Errorf("flags.go: expected one finding pinned to Flag bool")
	}
	return nil
}

func main() {
	delay := flag.Int("delay-ms", 12, "simulated delay per request (milliseconds)")
	root := flag.String("root", "", "directory to scan and lint (default: the current checkout)")
	maxInFlight := flag.Int("max-in-flight", 0, "simulate a service concurrency limit (0 disables rate limiting)")
	flag.Parse()
	if *delay < 0 {
		log.Fatal("--delay-ms must be non-negative")
	}
	if *maxInFlight < 0 {
		log.Fatal("--max-in-flight must be non-negative")
	}
	if err := run(*root, time.Duration(*delay)*time.Millisecond, *maxInFlight); err != nil {
		log.Fatal(err)
	}
}
