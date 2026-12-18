package logic

import (
	"GoMusic/misc/httputil"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

var (
	// ErrRateLimited indicates the upstream platform throttled requests (e.g. HTTP 429 or frequency messages).
	ErrRateLimited = errors.New("upstream rate limited")
	// ErrUpstreamBlocked indicates the upstream platform rejected the request due to WAF, risk control, or HTTP 403.
	ErrUpstreamBlocked = errors.New("upstream blocked request")
	// ErrNotFound indicates the target playlist does not exist or has been deleted (e.g. HTTP 404/410).
	ErrNotFound = errors.New("playlist not found")
)

// ClassifyUpstreamError maps known upstream HTTP status errors to sentinel errors
// while preserving wrapped error chains for callers inspecting details.
// Checks both *httputil.HTTPError and legacy *httputil.StatusError because
// HTTPError wraps *StatusError as a backward-compatibility shim for errors.As.
func ClassifyUpstreamError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidLink) ||
		errors.Is(err, ErrPrivatePlaylist) ||
		errors.Is(err, ErrNotFound) ||
		errors.Is(err, ErrRateLimited) ||
		errors.Is(err, ErrUpstreamBlocked) {
		return err
	}
	var statusCode int
	var httpErr *httputil.HTTPError
	var statusErr *httputil.StatusError
	switch {
	case errors.As(err, &httpErr):
		statusCode = httpErr.StatusCode
	case errors.As(err, &statusErr):
		statusCode = statusErr.Code
	default:
		return err
	}
	switch statusCode {
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: %w", ErrRateLimited, err)
	case http.StatusNotFound, http.StatusGone:
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case http.StatusForbidden:
		return fmt.Errorf("%w: %w", ErrUpstreamBlocked, err)
	default:
		return err
	}
}

// classifyBusinessMessage maps common upstream error messages across providers
// to sentinel errors. Deliberately excludes bare "limit" to avoid misclassifying
// non-rate-limit messages (such as playlist size or VIP limits).
func classifyBusinessMessage(message string) error {
	msg := strings.ToLower(strings.TrimSpace(message))
	if msg == "" {
		return nil
	}
	switch {
	case containsAny(msg, "privacy", "private", "私密", "未公开", "无权限", "仅自己"):
		return ErrPrivatePlaylist
	case containsAny(msg, "not exist", "not found", "deleted", "不存在", "已删除", "失效", "下架"):
		return ErrNotFound
	case containsAny(msg, "freq", "rate", "too many", "频繁", "限流"):
		return ErrRateLimited
	case containsAny(msg, "forbidden", "block", "captcha", "risk", "verify", "denied", "受限", "风控", "拦截", "验证"):
		return ErrUpstreamBlocked
	default:
		return nil
	}
}

func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// IsPermanentPlaylistError reports whether retrying or falling back across
// additional upstream endpoints is unlikely to change the outcome.
func IsPermanentPlaylistError(err error) bool {
	return errors.Is(err, ErrInvalidLink) ||
		errors.Is(err, ErrPrivatePlaylist) ||
		errors.Is(err, ErrNotFound)
}
