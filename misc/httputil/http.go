package httputil

import (
	"GoMusic/internal/musicurl"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	MaxResponseBytes  = 16 << 20
	maxRetryAttempts  = 2
	maxRetryAfterWait = 2 * time.Second
	defaultUserAgent  = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// These package-level hooks allow tests to speed up or fix backoff timing;
// they are not synchronized and must not be mutated under t.Parallel().
var (
	baseRetryDelay = 100 * time.Millisecond
	retryJitterFn  = func(maxN time.Duration) time.Duration {
		return rand.N(maxN)
	}
)

type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("音乐平台返回 HTTP %d", e.Code) }

// HTTPError represents a non-200 HTTP response with optional Retry-After guidance.
// newHTTPError wraps *StatusError in Err as a backward-compatibility shim so
// existing callers using errors.As(err, &statusErr) continue to match.
type HTTPError struct {
	StatusCode int
	RetryAfter time.Duration
	Err        error
}

func (e *HTTPError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("音乐平台返回 HTTP %d", e.StatusCode)
}

func (e *HTTPError) Unwrap() error {
	return e.Err
}

func newHTTPError(resp *http.Response) *HTTPError {
	return &HTTPError{
		StatusCode: resp.StatusCode,
		RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		Err:        &StatusError{Code: resp.StatusCode},
	}
}

// parseRetryAfter parses integer-seconds Retry-After headers (RFC 9110).
// HTTP-date values are intentionally ignored and return 0.
func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func isRetryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func isRetryableMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

func retryDelay(attempt int, status int, retryAfter time.Duration) time.Duration {
	if status == http.StatusTooManyRequests && retryAfter > 0 {
		return min(retryAfter, maxRetryAfterWait)
	}
	if baseRetryDelay <= 0 {
		return 0
	}
	delay := baseRetryDelay << attempt
	if delay > maxRetryAfterWait {
		delay = maxRetryAfterWait
	}
	jitter := retryJitterFn(baseRetryDelay)
	return min(delay+jitter, maxRetryAfterWait)
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type Client struct{ http *http.Client }

func NewClient(client *http.Client) *Client {
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	copy := *client
	if copy.Timeout <= 0 {
		copy.Timeout = 12 * time.Second
	}
	copy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 6 {
			return fmt.Errorf("音乐分享链接跳转次数过多")
		}
		provider, err := musicurl.Validate(req.URL)
		if err != nil {
			return err
		}
		initial, err := musicurl.Validate(via[0].URL)
		if err != nil || initial != provider {
			return fmt.Errorf("音乐分享链接跳转到了其他平台")
		}
		return nil
	}
	return &Client{http: &copy}
}

func (c *Client) request(ctx context.Context, method, address string, body io.Reader, headers map[string]string) (*http.Response, error) {
	// Step 1: Parse and validate target URL against allowed music platforms.
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	if _, err = musicurl.Validate(u); err != nil {
		return nil, err
	}
	// Step 2: Execute request with bounded retries for idempotent GET/HEAD calls without a body.
	canRetry := isRetryableMethod(method) && body == nil
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", defaultUserAgent)
		if body != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		if !canRetry || attempt >= maxRetryAttempts || !isRetryableStatus(resp.StatusCode) {
			return resp, nil
		}
		// Step 3: Close retried response body and back off while honoring ctx cancellation.
		wait := retryDelay(attempt, resp.StatusCode, parseRetryAfter(resp.Header.Get("Retry-After")))
		resp.Body.Close()
		if err := sleepWithContext(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// Resolve reads only redirect headers, avoiding a full share-page download just to extract its ID.
func (c *Client) Resolve(ctx context.Context, address string, headers map[string]string) (*url.URL, error) {
	resp, err := c.request(ctx, http.MethodGet, address, nil, headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, newHTTPError(resp)
	}
	return resp.Request.URL, nil
}

// Do applies a deadline, bounds the response size, and closes every response body.
func (c *Client) Do(ctx context.Context, method, address string, body io.Reader, headers map[string]string) ([]byte, *url.URL, error) {
	data, _, finalURL, err := c.DoWithCookies(ctx, method, address, body, headers)
	return data, finalURL, err
}

// DoWithCookies returns cookies set by a successful response while retaining
// the same host, timeout, redirect, body-size, and body-close protections as Do.
func (c *Client) DoWithCookies(ctx context.Context, method, address string, body io.Reader, headers map[string]string) ([]byte, []*http.Cookie, *url.URL, error) {
	// Step 1: Send validated request (with retry/backoff for idempotent calls).
	resp, err := c.request(ctx, method, address, body, headers)
	if err != nil {
		return nil, nil, nil, err
	}
	defer resp.Body.Close()
	// Step 2: Capture cookies before checking status so callers can inspect session cookies.
	cookies := resp.Cookies()
	// Step 3: Reject non-200 responses with structured HTTPError.
	if resp.StatusCode != http.StatusOK {
		return nil, cookies, resp.Request.URL, newHTTPError(resp)
	}
	// Step 4: Read response body with a strict size cap to prevent unbounded memory growth.
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, cookies, resp.Request.URL, err
	}
	if len(data) > MaxResponseBytes {
		return nil, cookies, resp.Request.URL, fmt.Errorf("音乐平台响应超过大小限制")
	}
	return data, cookies, resp.Request.URL, nil
}
