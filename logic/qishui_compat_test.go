package logic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"GoMusic/internal/musicurl"
	"GoMusic/misc/httputil"
	"GoMusic/misc/models"
)

func rawResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}
}

func TestQishui200FakeSuccessRotatesHosts(t *testing.T) {
	cases := []struct {
		name        string
		badStatus   int
		badBody     string
		wantErrType error
	}{
		{"html doctype challenge", http.StatusOK, "<!DOCTYPE html><html><body>captcha</body></html>", ErrUpstreamBlocked},
		{"html tag challenge", http.StatusOK, "<html><body>blocked</body></html>", ErrUpstreamBlocked},
		{"script challenge", http.StatusOK, "<script>location.reload()</script>", ErrUpstreamBlocked},
		{"body challenge", http.StatusOK, "<body>verify</body>", ErrUpstreamBlocked},
		{"invalid non-html", http.StatusOK, "not json at all", nil},
		{"json type mismatch", http.StatusOK, `{"status_code":"bad"}`, nil},
		{"business private msg", http.StatusOK, `{"status_code":1001,"status_msg":"playlist is private"}`, ErrPrivatePlaylist},
		{"business not found message", http.StatusOK, `{"status_code":1002,"message":"歌单不存在"}`, ErrNotFound},
		{"business rate limit", http.StatusOK, `{"status_code":1003,"status_msg":"too many requests"}`, ErrRateLimited},
		{"business blocked", http.StatusOK, `{"status_code":1004,"status_msg":"captcha required"}`, ErrUpstreamBlocked},
		{"business unknown", http.StatusOK, `{"status_code":9999,"status_msg":"unknown error"}`, nil},
		{"business code 404", http.StatusOK, `{"status_code":404}`, ErrNotFound},
		{"business code 410", http.StatusOK, `{"status_code":410}`, ErrNotFound},
		{"business code 429", http.StatusOK, `{"status_code":429}`, ErrRateLimited},
		{"business code 403", http.StatusOK, `{"status_code":403}`, ErrUpstreamBlocked},
		{"missing playlist info", http.StatusOK, `{"status_code":0,"playlist":null}`, nil},
		{"negative count", http.StatusOK, `{"status_code":0,"playlist":{"title":"Bad","count_tracks":-1}}`, nil},
		{"empty tracks with has_more", http.StatusOK, `{"status_code":0,"playlist":{"title":"Empty","count_tracks":0},"media_resources":[],"has_more":true}`, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hosts []string
			svc := testService(func(r *http.Request) (*http.Response, error) {
				hosts = append(hosts, r.URL.Host)
				if r.URL.Host == "beta-luna.douyin.com" {
					return rawResponse(r, tc.badStatus, tc.badBody), nil
				}
				return regressionQishuiPage(r, 1, regressionSongs("qishui", 1, 1), "", false), nil
			})
			list, err := svc.qishui(context.Background(), musicurl.Link{
				Provider: musicurl.Qishui, Kind: "playlist", ID: "123",
			})
			if err != nil {
				t.Fatalf("expected fallback host to succeed, got err=%v", err)
			}
			if len(list.Tracks) != 1 || len(hosts) < 2 || hosts[0] != "beta-luna.douyin.com" || hosts[1] != "api.qishui.com" {
				t.Fatalf("unexpected result: tracks=%d hosts=%v", len(list.Tracks), hosts)
			}

			// Verify all-hosts failure preserves sentinel error when expected.
			allBad := testService(func(r *http.Request) (*http.Response, error) {
				return rawResponse(r, tc.badStatus, tc.badBody), nil
			})
			_, _, err = allBad.qishuiPage(context.Background(), []byte(`{}`), 0, 0)
			if err == nil {
				t.Fatal("expected error when all hosts return bad payload")
			}
			if tc.wantErrType != nil && !errors.Is(err, tc.wantErrType) {
				t.Fatalf("err=%v, want errors.Is(_, %v)", err, tc.wantErrType)
			}
		})
	}
}

func TestQishuiHTTPStatusClassification(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   error
	}{
		{"429 rate limited", http.StatusTooManyRequests, ErrRateLimited},
		{"403 blocked", http.StatusForbidden, ErrUpstreamBlocked},
		{"404 not found", http.StatusNotFound, ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewService(httputil.NewClient(&http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return rawResponse(r, tc.status, "error"), nil
				}),
			}), nil, nil, 100, 1)
			_, err := svc.qishui(context.Background(), musicurl.Link{
				Provider: musicurl.Qishui, Kind: "playlist", ID: "123",
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err=%v, want %v", err, tc.want)
			}
		})
	}
}

func TestQishuiResolveAndPreviewPaths(t *testing.T) {
	t.Run("resolve error", func(t *testing.T) {
		svc := testService(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("network down")
		})
		link, _ := musicurl.Parse("https://qishui.douyin.com/s/badlink/")
		if _, err := svc.qishui(context.Background(), link); err == nil {
			t.Fatal("expected resolve error")
		}
	})

	t.Run("empty id uses preview html", func(t *testing.T) {
		// Force share HTML response directly via qishui with API failure.
		svc := testService(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				return rawResponse(r, http.StatusOK, `{"status_code":500}`), nil
			}
			html := `<html><script>window._ROUTER_DATA = {"loaderData":{"playlist_page":{"playlistInfo":{"title":"Preview","count_tracks":2},"medias":[{"type":"track","entity":{"track":{"id":"t1","name":"Song 1","artists":[{"name":""},{"name":"Artist A"}]}}}]}}};</script></html>`
			return rawResponse(r, http.StatusOK, html), nil
		})
		list, err := svc.qishui(context.Background(), musicurl.Link{
			Provider: musicurl.Qishui, Kind: "playlist", ID: "123",
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if list.Name != "Preview" || len(list.Tracks) != 1 || len(list.Warnings) == 0 {
			t.Fatalf("unexpected list: %#v", list)
		}
	})

	t.Run("partial api falls back to itself when preview fails", func(t *testing.T) {
		call := 0
		svc := testService(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet {
				return rawResponse(r, http.StatusNotFound, "no preview"), nil
			}
			call++
			if call == 1 {
				return regressionQishuiPage(r, 3, regressionSongs("qishui", 1, 1), "next", true), nil
			}
			return rawResponse(r, http.StatusOK, "<html>challenge</html>"), nil
		})
		list, err := svc.qishui(context.Background(), musicurl.Link{
			Provider: musicurl.Qishui, Kind: "playlist", ID: "123",
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(list.Tracks) != 1 || len(list.Warnings) == 0 {
			t.Fatalf("unexpected partial list: %#v", list)
		}
	})

	t.Run("context canceled in qishui and qishuiPage", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		svc := testService(func(r *http.Request) (*http.Response, error) {
			return rawResponse(r, http.StatusOK, "{}"), nil
		})
		if _, err := svc.qishui(ctx, musicurl.Link{Provider: musicurl.Qishui, Kind: "playlist", ID: "123"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if _, _, err := svc.qishuiPage(ctx, []byte(`{}`), 0, 0); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from qishuiPage, got %v", err)
		}
	})

	t.Run("context canceled after preview request", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		svc := testService(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				return rawResponse(r, http.StatusOK, `{"status_code":500}`), nil
			}
			cancel()
			return rawResponse(r, http.StatusOK, "<html></html>"), nil
		})
		if _, err := svc.qishui(ctx, musicurl.Link{Provider: musicurl.Qishui, Kind: "playlist", ID: "123"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after preview request, got %v", err)
		}
	})
}

func TestQishuiMediaCursorPagesAndParse(t *testing.T) {
	t.Run("media wrapper and empty cases", func(t *testing.T) {
		var m qishuiMedia
		if got := m.track(); got.Title != "" {
			t.Fatalf("expected empty track for non-track type, got %#v", got)
		}
		m.Type = "track"
		if got := m.track(); got.Title != "" {
			t.Fatalf("expected empty track for nil song, got %#v", got)
		}
		m.Entity.Track = &qishuiTrack{ID: "1", Name: "Outer"}
		m.Entity.TrackWrapper = &struct {
			Track *qishuiTrack `json:"track"`
		}{Track: &qishuiTrack{ID: "2", Name: "Wrapped", Artists: []struct {
			Name string `json:"name"`
		}{{Name: ""}, {Name: "Singer"}}}}
		got := m.track()
		if got.ID != "2" || got.Title != "Wrapped" || len(got.Artists) != 1 || got.Artists[0] != "Singer" {
			t.Fatalf("unexpected wrapped track: %#v", got)
		}
	})

	t.Run("qishuiCursor variants", func(t *testing.T) {
		if c := qishuiCursor(json.RawMessage(`"abc"`)); c != "abc" {
			t.Fatalf("got %q", c)
		}
		if c := qishuiCursor(json.RawMessage(`42`)); c != "42" {
			t.Fatalf("got %q", c)
		}
		if c := qishuiCursor(json.RawMessage(`{}`)); c != "" {
			t.Fatalf("got %q", c)
		}
	})

	t.Run("qishuiPages edge cases", func(t *testing.T) {
		// Duplicate-only page
		pageNum := 0
		dupSvc := testService(func(r *http.Request) (*http.Response, error) {
			pageNum++
			if pageNum == 1 {
				return regressionQishuiPage(r, 2, regressionSongs("qishui", 1, 1), "1", true), nil
			}
			return regressionQishuiPage(r, 2, regressionSongs("qishui", 1, 1), "2", true), nil
		})
		if _, err := dupSvc.qishuiPages(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "没有返回新的歌曲") {
			t.Fatalf("expected duplicate page error, got %v", err)
		}

		// MaxSongs reached with HasMore and unknown/small total
		maxSvc := testService(func(r *http.Request) (*http.Response, error) {
			return regressionQishuiPage(r, 1, regressionSongs("qishui", 1, 1), "1", true), nil
		})
		maxSvc.MaxSongs = 1
		list, err := maxSvc.qishuiPages(context.Background(), "1")
		if err != nil || len(list.Warnings) == 0 {
			t.Fatalf("expected max-songs warning, list=%#v err=%v", list, err)
		}

		// Total count unknown warning
		noTotalSvc := testService(func(r *http.Request) (*http.Response, error) {
			body := `{"status_code":0,"playlist":{"title":"NoTotal"},"media_resources":[{"type":"track","entity":{"track":{"id":"1","name":"S1"}}}],"has_more":false}`
			return rawResponse(r, http.StatusOK, body), nil
		})
		list, err = noTotalSvc.qishuiPages(context.Background(), "1")
		if err != nil || len(list.Warnings) == 0 || !strings.Contains(list.Warnings[0], "总数") {
			t.Fatalf("expected unknown total warning, list=%#v err=%v", list, err)
		}

		// Cursor does not advance
		stalledSvc := testService(func(r *http.Request) (*http.Response, error) {
			return regressionQishuiPage(r, 5, regressionSongs("qishui", 1, 1), "0", true), nil
		})
		if _, err := stalledSvc.qishuiPages(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "未继续") {
			t.Fatalf("expected stalled cursor error, got %v", err)
		}

		// Pagination limit exceeded (100 pages)
		loopIdx := 0
		loopSvc := testService(func(r *http.Request) (*http.Response, error) {
			loopIdx++
			return regressionQishuiPage(r, 500, regressionSongs("qishui", loopIdx, 1), strconv.Itoa(loopIdx), true), nil
		})
		if _, err := loopSvc.qishuiPages(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "超过限制") {
			t.Fatalf("expected page limit error, got %v", err)
		}

		// Known empty playlist succeeds
		emptySvc := testService(func(r *http.Request) (*http.Response, error) {
			return rawResponse(r, http.StatusOK, `{"status_code":0,"playlist":{"title":"Empty","count_tracks":0},"media_resources":[],"has_more":false}`), nil
		})
		list, err = emptySvc.qishuiPages(context.Background(), "1")
		if err != nil || list.Name != "Empty" || len(list.Tracks) != 0 {
			t.Fatalf("expected known empty playlist, list=%#v err=%v", list, err)
		}
	})

	t.Run("parseQishui edge cases", func(t *testing.T) {
		inputs := []string{
			`<html><script>var x = 1;</script></html>`,
			`<html><script>window._ROUTER_DATA;</script></html>`,
			`<html><script>window._ROUTER_DATA = {not json};</script></html>`,
			`<html><script>window._ROUTER_DATA = {"loaderData":{}};</script></html>`,
		}
		for _, html := range inputs {
			if _, err := parseQishui(strings.NewReader(html)); err == nil {
				t.Fatalf("expected parse error for %s", html)
			}
		}
		valid := `<html><script>window._ROUTER_DATA = {"loaderData":{"playlist_page":{"playlistInfo":{"title":"OK","count_tracks":1},"medias":[{"type":"track","entity":{"track":{"id":"1","name":"Song"}}},{"type":"track","entity":{"track":{"id":"1","name":"Song"}}}]}}}; trailing();</script></html>`
		list, err := parseQishui(strings.NewReader(valid))
		if err != nil || list.Name != "OK" || len(list.Tracks) != 1 {
			t.Fatalf("unexpected parsed list=%#v err=%v", list, err)
		}
		if _, err := parseQishui(iotest.ErrReader(errors.New("read failed"))); err == nil {
			t.Fatal("expected reader error")
		}
		var _ *models.SongList = list
	})
}
