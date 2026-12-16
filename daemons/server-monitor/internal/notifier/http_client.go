package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultHTTPTimeout    = 5 * time.Second
	defaultTotalTimeout   = 15 * time.Second
	maxResponseBodyBytes  = 64 * 1024
	defaultMaxRetries     = 2
	defaultRetryBaseDelay = 250 * time.Millisecond
)

// httpPoster provides shared JSON HTTP POST delivery with bounded retries on
// transient failures (network errors, timeouts, HTTP 429, and 5xx).
type httpPoster struct {
	client         *http.Client
	attemptTimeout time.Duration
	maxRetries     int
	retryBaseDelay time.Duration
}

func newHTTPPoster() httpPoster {
	return httpPoster{
		client: &http.Client{
			Timeout: defaultHTTPTimeout,
		},
		attemptTimeout: defaultHTTPTimeout,
		maxRetries:     defaultMaxRetries,
		retryBaseDelay: defaultRetryBaseDelay,
	}
}

// SetTransport configures a custom HTTP transport (useful for tests or proxies).
func (p *httpPoster) SetTransport(rt http.RoundTripper) {
	p.client.Transport = rt
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func waitWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func redactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "[redacted-url]"
	}
	return u.Scheme + "://" + u.Host + "/[redacted]"
}

func sanitizeTransportError(err error, rawURL string) error {
	if err == nil {
		return nil
	}
	redacted := redactURL(rawURL)
	var ue *url.Error
	if errors.As(err, &ue) {
		return &url.Error{
			Op:  ue.Op,
			URL: redacted,
			Err: ue.Err,
		}
	}
	if rawURL != "" && strings.Contains(err.Error(), rawURL) {
		return errors.New(strings.ReplaceAll(err.Error(), rawURL, redacted))
	}
	return err
}

func (p *httpPoster) postJSON(ctx context.Context, targetURL string, payload any, headers map[string]string) (int, []byte, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to marshal payload: %w", err)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTotalTimeout)
		defer cancel()
	}

	attemptTimeout := p.attemptTimeout
	if attemptTimeout <= 0 {
		attemptTimeout = defaultHTTPTimeout
	}

	maxAttempts := 1 + p.maxRetries
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	var (
		lastStatus int
		lastBody   []byte
		lastErr    error
	)

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			delay := p.retryBaseDelay << (attempt - 1)
			if err := waitWithContext(ctx, delay); err != nil {
				if lastErr != nil {
					return 0, nil, lastErr
				}
				return lastStatus, lastBody, nil
			}
		}

		attemptCtx, attemptCancel := context.WithTimeout(ctx, attemptTimeout)
		req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
		if err != nil {
			attemptCancel()
			return 0, nil, fmt.Errorf("failed to create request: %w", sanitizeTransportError(err, targetURL))
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}

		resp, err := p.client.Do(req)
		if err != nil {
			attemptCancel()
			sanitized := sanitizeTransportError(err, targetURL)
			lastErr = sanitized
			lastStatus = 0
			lastBody = nil
			// Only stop retrying if the outer context itself is done.
			if ctx.Err() != nil {
				return 0, nil, sanitized
			}
			continue
		}

		// Always drain up to 64KB so HTTP keep-alive connections can be reused.
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
		_ = resp.Body.Close()
		attemptCancel()

		lastStatus = resp.StatusCode
		lastBody = respBody
		lastErr = nil

		if !isRetryableStatus(resp.StatusCode) {
			return resp.StatusCode, respBody, nil
		}
	}

	return lastStatus, lastBody, lastErr
}
