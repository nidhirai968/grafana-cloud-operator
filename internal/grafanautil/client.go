package grafanautil

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// httpClient is shared by every controller. The timeout stops a hung
// connection to Grafana from blocking a reconcile worker forever.
var httpClient = &http.Client{Timeout: 30 * time.Second}

// maxErrorBody caps how much of an error response is kept in logs and status.
const maxErrorBody = 2048

// Config holds the Grafana Cloud connection settings read from the environment.
type Config struct {
	URL       string
	APIKey    string
	ClusterID string
}

// ErrMissingConfig is returned when a required environment variable is unset.
var ErrMissingConfig = errors.New(
	"GRAFANA_CLOUD_URL, GRAFANA_CLOUD_API_KEY and CLUSTER_ID must all be set")

// LoadConfig reads GRAFANA_CLOUD_URL, GRAFANA_CLOUD_API_KEY and CLUSTER_ID.
// All three are required: CLUSTER_ID scopes ownership, and without it the
// operator cannot tell its own resources from another cluster's.
func LoadConfig() (Config, error) {
	cfg := Config{
		URL:       strings.TrimSuffix(strings.TrimSpace(os.Getenv("GRAFANA_CLOUD_URL")), "/"),
		APIKey:    strings.TrimSpace(os.Getenv("GRAFANA_CLOUD_API_KEY")),
		ClusterID: strings.TrimSpace(os.Getenv("CLUSTER_ID")),
	}
	if cfg.URL == "" || cfg.APIKey == "" || cfg.ClusterID == "" {
		return cfg, Permanent(ErrMissingConfig)
	}
	return cfg, nil
}

// APIError is a non-2xx response from Grafana.
type APIError struct {
	Method     string
	Path       string
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Body)
}

// IsNotFound reports whether err is a 404 from Grafana.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// IsConflict reports whether err is a 409 or 412 from Grafana.
func IsConflict(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) &&
		(apiErr.StatusCode == http.StatusConflict || apiErr.StatusCode == http.StatusPreconditionFailed)
}

// IsRetryable reports whether a failed call may succeed if tried again:
// network errors, timeouts, 429 and 5xx. Other 4xx responses mean the
// request itself is wrong and retrying will not help.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var perm *permanentError
	if errors.As(err, &perm) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode >= 500
	}
	return true
}

type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// Permanent marks err as one that retrying will not fix, such as an invalid
// spec or a resource owned by someone else.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err: err}
}

// Do sends a request to Grafana. in, when not nil, is sent as JSON; out, when
// not nil, receives the decoded JSON response. Any non-2xx status is returned
// as an *APIError.
func (c Config) Do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode request body: %w", err)
		}
		body = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return &APIError{Method: method, Path: path, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}

	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode %s %s response: %w", method, path, err)
	}
	return nil
}
