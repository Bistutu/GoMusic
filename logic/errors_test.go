package logic

import (
	"GoMusic/misc/httputil"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestClassifyUpstreamError(t *testing.T) {
	if got := ClassifyUpstreamError(nil); got != nil {
		t.Fatalf("expected nil, got %v", got)
	}

	// Already-classified sentinels pass through unchanged.
	for _, sentinel := range []error{ErrInvalidLink, ErrPrivatePlaylist, ErrNotFound, ErrRateLimited, ErrUpstreamBlocked} {
		wrapped := fmt.Errorf("ctx: %w", sentinel)
		if got := ClassifyUpstreamError(wrapped); got != wrapped {
			t.Fatalf("expected passthrough for %v, got %v", sentinel, got)
		}
	}

	// Non-HTTP errors pass through unchanged.
	other := errors.New("network reset")
	if got := ClassifyUpstreamError(other); got != other {
		t.Fatalf("expected passthrough for non-HTTP error, got %v", got)
	}

	// HTTPError mappings preserve both sentinel and original HTTPError/StatusError chain.
	for _, tt := range []struct {
		code int
		want error
	}{
		{http.StatusTooManyRequests, ErrRateLimited},
		{http.StatusNotFound, ErrNotFound},
		{http.StatusGone, ErrNotFound},
		{http.StatusForbidden, ErrUpstreamBlocked},
	} {
		orig := &httputil.HTTPError{
			StatusCode: tt.code,
			RetryAfter: 2 * time.Second,
			Err:        &httputil.StatusError{Code: tt.code},
		}
		got := ClassifyUpstreamError(orig)
		if !errors.Is(got, tt.want) {
			t.Fatalf("code %d: got %v, want %v", tt.code, got, tt.want)
		}
		var httpErr *httputil.HTTPError
		if !errors.As(got, &httpErr) || httpErr.RetryAfter != 2*time.Second {
			t.Fatalf("code %d: lost HTTPError chain: %v", tt.code, got)
		}
		var statusErr *httputil.StatusError
		if !errors.As(got, &statusErr) || statusErr.Code != tt.code {
			t.Fatalf("code %d: lost StatusError chain: %v", tt.code, got)
		}
	}

	// Raw StatusError mappings.
	gotStatus := ClassifyUpstreamError(&httputil.StatusError{Code: http.StatusNotFound})
	if !errors.Is(gotStatus, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for StatusError 404, got %v", gotStatus)
	}

	// Unmapped HTTP status passes through unchanged.
	unmapped := &httputil.HTTPError{StatusCode: http.StatusInternalServerError}
	if got := ClassifyUpstreamError(unmapped); got != unmapped {
		t.Fatalf("expected passthrough for HTTP 500, got %v", got)
	}
}

func TestPermanentPlaylistError(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{ErrInvalidLink, true},
		{fmt.Errorf("wrapped: %w", ErrPrivatePlaylist), true},
		{ErrNotFound, true},
		{ErrRateLimited, false},
		{ErrUpstreamBlocked, false},
		{errors.New("temporary"), false},
	} {
		if got := IsPermanentPlaylistError(tt.err); got != tt.want {
			t.Errorf("IsPermanentPlaylistError(%v)=%v want=%v", tt.err, got, tt.want)
		}
	}
}

func TestClassifyBusinessMessage(t *testing.T) {
	for _, tt := range []struct {
		msg  string
		want error
	}{
		{"", nil},
		{"   ", nil},
		{"song list size limit exceeded", nil},
		{"unknown upstream error", nil},
		{"playlist is private", ErrPrivatePlaylist},
		{"该歌单未公开", ErrPrivatePlaylist},
		{"playlist not found", ErrNotFound},
		{"歌单已下架", ErrNotFound},
		{"too many requests", ErrRateLimited},
		{"请求过于频繁", ErrRateLimited},
		{"rate limit reached", ErrRateLimited},
		{"captcha required", ErrUpstreamBlocked},
		{"触发风控拦截", ErrUpstreamBlocked},
	} {
		if got := classifyBusinessMessage(tt.msg); !errors.Is(got, tt.want) {
			t.Errorf("classifyBusinessMessage(%q)=%v want=%v", tt.msg, got, tt.want)
		}
	}
}
