package httputil

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type observedBody struct {
	io.Reader
	closed bool
}

func (b *observedBody) Close() error { b.closed = true; return nil }

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestRedirectHostValidationAndBodyClosure(t *testing.T) {
	for _, location := range []string{"http://127.0.0.1/private", "https://evil.test/x", "https://qishui.douyin.com/s/x/"} {
		calls := 0
		body := &observedBody{Reader: strings.NewReader("redirect")}
		client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 302, Body: body, Header: http.Header{"Location": []string{location}}, Request: r}, nil
		})})
		_, _, err := client.Do(context.Background(), "GET", "https://c6.y.qq.com/base/fcgi-bin/u?__=x", nil, nil)
		if err == nil || calls != 1 || !body.closed {
			t.Fatalf("redirect accepted/leaked: %s err=%v calls=%d closed=%v", location, err, calls, body.closed)
		}
	}
}

func TestTooManyRedirects(t *testing.T) {
	calls := 0
	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusFound,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     http.Header{"Location": []string{"https://c6.y.qq.com/base/fcgi-bin/u?__=" + strings.Repeat("a", calls)}},
			Request:    r,
		}, nil
	})})
	_, err := client.Resolve(context.Background(), "https://c6.y.qq.com/base/fcgi-bin/u?__=0", nil)
	if err == nil || !strings.Contains(err.Error(), "跳转次数过多") {
		t.Fatalf("expected too many redirects error, got %v", err)
	}
}

func TestKuwoShortLinkCannotRedirectToAnotherProvider(t *testing.T) {
	calls := 0
	body := &observedBody{Reader: strings.NewReader("redirect")}
	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusFound, Body: body, Header: http.Header{"Location": []string{"https://qishui.douyin.com/s/share"}}, Request: r}, nil
	})})
	if _, err := client.Resolve(context.Background(), "https://t.kuwo.cn/AbC123", nil); err == nil || calls != 1 || !body.closed {
		t.Fatalf("cross-provider redirect accepted or body leaked: err=%v calls=%d closed=%v", err, calls, body.closed)
	}
}

func TestUnsupportedProviderIsRejectedBeforeTransport(t *testing.T) {
	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected outbound request to %s", r.URL.Host)
		return nil, nil
	})})
	if _, err := client.Resolve(context.Background(), "https://link.deezer.com/s/32zD0iv1H70Dypq0V2AHe", nil); err == nil {
		t.Fatal("expected unsupported provider to be rejected")
	}
}

func TestResponseLimitAndHTTPStatus(t *testing.T) {
	for _, tt := range []struct {
		status int
		body   string
	}{{200, strings.Repeat("x", MaxResponseBytes+1)}, {403, "forbidden"}} {
		body := &observedBody{Reader: strings.NewReader(tt.body)}
		client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tt.status, Body: body, Header: make(http.Header), Request: r}, nil
		})})
		if _, _, err := client.Do(context.Background(), "GET", "https://music.163.com/api/test", nil, nil); err == nil {
			t.Fatal("bad response accepted")
		}
		if !body.closed {
			t.Fatal("body leaked")
		}
	}
}

func TestRelativeRedirect(t *testing.T) {
	calls := 0
	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return &http.Response{StatusCode: 302, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{"Location": []string{"/n/ryqq/playlist/1"}}, Request: r}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header), Request: r}, nil
	})})
	_, final, err := client.Do(context.Background(), "GET", "https://c6.y.qq.com/start", nil, nil)
	if err != nil || final.Path != "/n/ryqq/playlist/1" {
		t.Fatalf("relative redirect failed: %v %v", final, err)
	}
}

type unreadBody struct {
	read   bool
	closed bool
}

func (b *unreadBody) Read(_ []byte) (int, error) { b.read = true; return 0, io.EOF }
func (b *unreadBody) Close() error               { b.closed = true; return nil }

func TestResolveClosesWithoutDownloadingSharePage(t *testing.T) {
	body := &unreadBody{}
	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: body, Header: make(http.Header), Request: r}, nil
	})})
	final, err := client.Resolve(context.Background(), "https://y.qq.com/n/ryqq/playlist/1", nil)
	if err != nil || final == nil || body.read || !body.closed {
		t.Fatalf("err=%v read=%v closed=%v", err, body.read, body.closed)
	}
}

func TestDoWithCookiesReturnsResponseCookiesAndClosesBody(t *testing.T) {
	body := &observedBody{Reader: strings.NewReader("ok")}
	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		header := make(http.Header)
		header.Add("Set-Cookie", "Hm_Iuvt_test=0123456789abcdef; Path=/; HttpOnly")
		return &http.Response{StatusCode: http.StatusOK, Body: body, Header: header, Request: r}, nil
	})})

	data, cookies, final, err := client.DoWithCookies(context.Background(), http.MethodGet, "https://www.kuwo.cn/", nil, nil)
	if err != nil || string(data) != "ok" || final == nil || final.Host != "www.kuwo.cn" || !body.closed {
		t.Fatalf("data=%q final=%v err=%v closed=%v", data, final, err, body.closed)
	}
	if len(cookies) != 1 || cookies[0].Name != "Hm_Iuvt_test" || cookies[0].Value != "0123456789abcdef" {
		t.Fatalf("unexpected cookies: %#v", cookies)
	}
}

func TestNewClientDefaults(t *testing.T) {
	c := NewClient(nil)
	if c.http.Timeout != 12*time.Second {
		t.Fatalf("expected 12s default timeout, got %v", c.http.Timeout)
	}
}

func TestDefaultUserAgentAndOverride(t *testing.T) {
	var seen []string
	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r.Header.Get("User-Agent"))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header), Request: r}, nil
	})})
	if _, _, err := client.Do(context.Background(), http.MethodGet, "https://music.163.com/api/test", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Do(context.Background(), http.MethodGet, "https://music.163.com/api/test", nil, map[string]string{"User-Agent": "CustomUA/1.0"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(seen[0], "GoMusic") || !strings.Contains(seen[0], "Mozilla/5.0") {
		t.Fatalf("unexpected default UA: %q", seen[0])
	}
	if seen[1] != "CustomUA/1.0" {
		t.Fatalf("explicit UA was not respected: %q", seen[1])
	}
}

func TestHTTPErrorAndStatusErrorCompat(t *testing.T) {
	errWithoutInner := &HTTPError{StatusCode: http.StatusTooManyRequests, RetryAfter: 3 * time.Second}
	if errWithoutInner.Error() != "音乐平台返回 HTTP 429" || errWithoutInner.Unwrap() != nil {
		t.Fatalf("unexpected HTTPError: %q unwrap=%v", errWithoutInner.Error(), errWithoutInner.Unwrap())
	}

	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Body:       io.NopCloser(strings.NewReader("blocked")),
			Header:     http.Header{"Retry-After": []string{"5"}},
			Request:    r,
		}, nil
	})})
	_, err := client.Resolve(context.Background(), "https://music.163.com/api/test", nil)
	if err == nil || err.Error() != "音乐平台返回 HTTP 403" {
		t.Fatalf("unexpected error: %v", err)
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusForbidden || httpErr.RetryAfter != 5*time.Second {
		t.Fatalf("HTTPError mismatch: %+v", httpErr)
	}
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.Code != http.StatusForbidden {
		t.Fatalf("StatusError compatibility broken: %+v", statusErr)
	}
}

func TestParseRetryAfter(t *testing.T) {
	tests := map[string]time.Duration{
		"":            0,
		"   ":         0,
		"invalid":     0,
		"0":           0,
		"-2":          0,
		"1":           time.Second,
		" 12 ":        12 * time.Second,
		"Wed, 21 Oct": 0,
	}
	for input, want := range tests {
		if got := parseRetryAfter(input); got != want {
			t.Errorf("parseRetryAfter(%q)=%v want=%v", input, got, want)
		}
	}
}

func TestRetryDelayCapsAtTwoSeconds(t *testing.T) {
	if got := retryDelay(0, http.StatusBadGateway, 0); got < baseRetryDelay || got >= 2*baseRetryDelay {
		t.Fatalf("expected jittered default retry delay in [%v, %v), got %v", baseRetryDelay, 2*baseRetryDelay, got)
	}
	origBase, origJitter := baseRetryDelay, retryJitterFn
	defer func() {
		baseRetryDelay = origBase
		retryJitterFn = origJitter
	}()
	baseRetryDelay = 100 * time.Millisecond
	retryJitterFn = func(time.Duration) time.Duration { return 0 }

	if got := retryDelay(0, http.StatusTooManyRequests, 30*time.Second); got != 2*time.Second {
		t.Fatalf("expected 429 retryAfter capped at 2s, got %v", got)
	}
	if got := retryDelay(0, http.StatusTooManyRequests, 500*time.Millisecond); got != 500*time.Millisecond {
		t.Fatalf("expected 429 retryAfter 500ms, got %v", got)
	}
	baseRetryDelay = 2 * time.Second
	if got := retryDelay(2, http.StatusBadGateway, 0); got != 2*time.Second {
		t.Fatalf("expected exponential backoff capped at 2s, got %v", got)
	}
	baseRetryDelay = 0
	if got := retryDelay(0, http.StatusBadGateway, 0); got != 0 {
		t.Fatalf("expected 0 delay when baseRetryDelay <= 0, got %v", got)
	}
}

func TestRetryOn429AndTransient5xx(t *testing.T) {
	origBase, origJitter := baseRetryDelay, retryJitterFn
	defer func() {
		baseRetryDelay = origBase
		retryJitterFn = origJitter
	}()
	baseRetryDelay = time.Millisecond
	retryJitterFn = func(time.Duration) time.Duration { return 0 }

	for _, status := range []int{http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
		calls := 0
		var bodies []*observedBody
		client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			body := &observedBody{Reader: strings.NewReader("resp")}
			bodies = append(bodies, body)
			if calls < 3 {
				return &http.Response{StatusCode: status, Body: body, Header: make(http.Header), Request: r}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: body, Header: make(http.Header), Request: r}, nil
		})})
		data, _, err := client.Do(context.Background(), http.MethodGet, "https://music.163.com/api/test", nil, nil)
		if err != nil || string(data) != "resp" || calls != 3 {
			t.Fatalf("status %d: data=%q err=%v calls=%d", status, data, err, calls)
		}
		for i, b := range bodies {
			if !b.closed {
				t.Fatalf("status %d body %d leaked", status, i)
			}
		}
	}

	// Exhausted retries return HTTPError with RetryAfter preserved.
	calls := 0
	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Body:       io.NopCloser(strings.NewReader("slow down")),
			Header:     http.Header{"Retry-After": []string{"0"}},
			Request:    r,
		}, nil
	})})
	_, _, err := client.Do(context.Background(), http.MethodHead, "https://music.163.com/api/test", nil, nil)
	var httpErr *HTTPError
	if calls != 3 || !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 3 attempts and 429 HTTPError, got calls=%d err=%v", calls, err)
	}
}

func TestNoRetryForPost403404OrContextCanceled(t *testing.T) {
	origBase, origJitter := baseRetryDelay, retryJitterFn
	defer func() {
		baseRetryDelay = origBase
		retryJitterFn = origJitter
	}()
	baseRetryDelay = 500 * time.Millisecond
	retryJitterFn = func(time.Duration) time.Duration { return 0 }

	// POST with body must not retry even on 503.
	calls := 0
	client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Fatalf("missing default content-type header: %q", r.Header.Get("Content-Type"))
		}
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header), Request: r}, nil
	})})
	_, _, err := client.Do(context.Background(), http.MethodPost, "https://music.163.com/api/test", strings.NewReader("a=1"), nil)
	if calls != 1 || err == nil {
		t.Fatalf("POST should not retry: calls=%d err=%v", calls, err)
	}

	// GET on 403 and 404 must not retry.
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		calls = 0
		client := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header), Request: r}, nil
		})})
		_, _, err := client.Do(context.Background(), http.MethodGet, "https://music.163.com/api/test", nil, nil)
		if calls != 1 || err == nil {
			t.Fatalf("status %d should not retry: calls=%d err=%v", status, calls, err)
		}
	}

	// Context cancellation during retry sleep aborts promptly and closes body.
	ctx, cancel := context.WithCancel(context.Background())
	body := &observedBody{Reader: strings.NewReader("retry")}
	calls = 0
	client = NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		cancel()
		return &http.Response{StatusCode: http.StatusTooManyRequests, Body: body, Header: make(http.Header), Request: r}, nil
	})})
	_, _, err = client.Do(ctx, http.MethodGet, "https://music.163.com/api/test", nil, nil)
	if !errors.Is(err, context.Canceled) || calls != 1 || !body.closed {
		t.Fatalf("expected context.Canceled with closed body: err=%v calls=%d closed=%v", err, calls, body.closed)
	}
}

func TestRequestAndReadErrorPaths(t *testing.T) {
	client := NewClient(nil)
	if _, _, err := client.Do(context.Background(), http.MethodGet, "://bad-url", nil, nil); err == nil {
		t.Fatal("expected parse error for bad URL")
	}
	if _, _, err := client.Do(context.Background(), "BAD METHOD", "https://music.163.com/api/test", nil, nil); err == nil {
		t.Fatal("expected NewRequestWithContext error for invalid method")
	}

	readErrClient := NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(errReader{}), Header: make(http.Header), Request: r}, nil
	})})
	if _, _, err := readErrClient.Do(context.Background(), http.MethodGet, "https://music.163.com/api/test", nil, nil); err == nil {
		t.Fatal("expected read error")
	}
}
