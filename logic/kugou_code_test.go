package logic

import (
	"GoMusic/internal/musicurl"
	"GoMusic/misc/models"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestKugouCodeRetrievesPublicPlaylist(t *testing.T) {
	for _, tc := range []struct {
		name, input, behavior        string
		total, returned, limit, want int
		complete, invalid, fail      bool
	}{
		{"original-twelve", "40725013", "collection", 12, 12, 10000, 12, true, false, false},
		{"labelled-code", "酷狗码：40725013", "collection", 12, 12, 10000, 12, true, false, false},
		{"leading-zero", "00725013", "collection", 12, 12, 10000, 12, true, false, false},
		{"other-code", "24681357", "collection", 25, 25, 10000, 25, true, false, false},
		{"large-2800", "40725013", "collection", 2800, 2800, 10000, 2800, true, false, false},
		{"export-limit", "40725013", "collection", 2800, 2800, 500, 500, false, false, false},
		{"smaller-page-total", "40725013", "collection", 2800, 10, 10000, 10, false, false, false},
		{"special-playlist", "40725013", "special", 12, 12, 10000, 12, true, false, false},
		{"inline-complete", "40725013", "inline", 12, 12, 10000, 12, true, false, false},
		{"inline-partial", "40725013", "inline", 12, 10, 10000, 10, false, false, false},
		{"inline-unknown-total", "40725013", "unknown-total", 0, 10, 10000, 10, false, false, false},
		{"expired-code", "40725013", "expired", 0, 0, 10000, 0, false, true, true},
		{"not-a-playlist", "40725013", "single-song", 1, 1, 10000, 0, false, true, true},
		{"missing-info", "40725013", "missing-info", 0, 0, 10000, 0, false, false, true},
		{"untrusted-collection", "40725013", "untrusted", 12, 0, 10000, 0, false, false, true},
		{"bad-json", "40725013", "bad-json", 0, 0, 10000, 0, false, false, true},
		{"upstream-timeout", "40725013", "timeout", 0, 0, 10000, 0, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			collection := "collection_3_606105881_4_0"
			if tc.input == "24681357" {
				collection = "collection_3_123456_8_0"
			}
			s := testService(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host == "t.kugou.com" && r.URL.Path == "/command/" {
					if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
						t.Fatalf("invalid code protocol: %s %s", r.Method, r.Header.Get("Content-Type"))
					}
					var request struct {
						Data string `json:"data"`
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Fatal(err)
					}
					if request.Data != strings.TrimPrefix(tc.input, "酷狗码：") {
						t.Fatalf("wrong code %q", request.Data)
					}
					if tc.behavior == "timeout" {
						return nil, context.DeadlineExceeded
					}
					if tc.behavior == "bad-json" {
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("not json")), Header: make(http.Header), Request: r}, nil
					}
					if tc.behavior == "expired" {
						return response(r, map[string]any{"status": 0, "err_code": 10001}), nil
					}
					if tc.behavior == "missing-info" {
						return response(r, map[string]any{"status": 1, "data": map[string]any{}}), nil
					}
					info := map[string]any{"type": 4, "id": "4", "userid": "606105881", "name": "Code playlist", "count": tc.total, "global_collection_id": collection}
					var songs []map[string]any
					switch tc.behavior {
					case "special":
						info["type"], info["id"], info["global_collection_id"] = 2, "42", ""
					case "single-song":
						info["type"] = 1
					case "untrusted":
						info["global_collection_id"] = "https://evil.test/playlist"
					case "inline", "unknown-total":
						delete(info, "global_collection_id")
						songs = regressionSongs("kugou", 1, tc.returned)
						if tc.behavior == "unknown-total" {
							delete(info, "count")
						}
					}
					return response(r, map[string]any{"status": 1, "data": map[string]any{"info": info, "list": songs}}), nil
				}
				if r.URL.Host != "mobiles.kugou.com" && r.URL.Host != "pubsongscdn.kugou.com" && r.URL.Host != "mobilecdn.kugou.com" {
					t.Fatalf("unexpected host %s", r.URL.Host)
				}
				if strings.Contains(r.URL.Path, "/info") {
					return response(r, map[string]any{"status": 1, "data": map[string]any{"specialname": "Collection name", "songcount": tc.returned}}), nil
				}
				if tc.behavior == "special" {
					if r.URL.Query().Get("specialid") != "42" {
						t.Fatal("wrong special ID")
					}
				} else if r.URL.Query().Get("global_collection_id") != collection {
					t.Fatalf("wrong collection: %s", r.URL)
				}
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				start := (page-1)*100 + 1
				n := max(0, min(100, tc.returned-start+1))
				return regressionKugouPage(r, tc.returned, regressionSongs("kugou", start, n)), nil
			})
			s.MaxSongs = tc.limit
			list, err := s.Fetch(context.Background(), tc.input, Options{Detailed: true})
			if tc.fail {
				if err == nil || (tc.invalid && !errors.Is(err, ErrInvalidLink)) {
					t.Fatalf("expected failure invalid=%v, got %#v %v", tc.invalid, list, err)
				}
				if tc.behavior == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if list.Source != "kugou" || list.Name != "Code playlist" || list.SongsCount != tc.want || list.TotalCount != max(tc.total, tc.want) || list.Complete != tc.complete {
				t.Fatalf("got %d/%d complete=%v name=%q calls=%d", list.SongsCount, list.TotalCount, list.Complete, list.Name, calls)
			}
			if !tc.complete && len(list.Warnings) == 0 {
				t.Fatal("partial result lacks warning")
			}
			if len(list.Tracks) != len(list.Songs) {
				t.Fatal("formatted and raw counts disagree")
			}
			if calls == 0 {
				t.Fatal(fmt.Errorf("code did not reach official API"))
			}
		})
	}
}

func TestKugouCodeErrorClassificationAndEdgeCases(t *testing.T) {
	t.Run("http-status-errors", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			code int
			want error
		}{
			{"403-blocked", http.StatusForbidden, ErrUpstreamBlocked},
			{"429-rate-limited", http.StatusTooManyRequests, ErrRateLimited},
			{"404-not-found", http.StatusNotFound, ErrNotFound},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s := testService(func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader("err")), Header: make(http.Header), Request: r}, nil
				})
				_, err := s.kugouCode(context.Background(), "40725013")
				if !errors.Is(err, tc.want) {
					t.Fatalf("got err=%v, want %v", err, tc.want)
				}
			})
		}
	})

	t.Run("html-challenge-page", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("<html><body>安全验证 captcha</body></html>")), Header: make(http.Header), Request: r}, nil
		})
		_, err := s.kugouCode(context.Background(), "40725013")
		if !errors.Is(err, ErrUpstreamBlocked) {
			t.Fatalf("got err=%v, want ErrUpstreamBlocked", err)
		}
	})

	t.Run("inline-exceeds-count-warns", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			return response(r, map[string]any{
				"status": 1,
				"data": map[string]any{
					"info": map[string]any{"type": 4, "name": "Code list", "count": 1},
					"list": regressionSongs("kugou", 1, 2),
				},
			}), nil
		})
		list, err := s.kugouCode(context.Background(), "40725013")
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Tracks) != 2 || len(list.Warnings) == 0 {
			t.Fatalf("expected warning for count mismatch, got tracks=%d warnings=%v", len(list.Tracks), list.Warnings)
		}
	})

	t.Run("inline-empty-known-zero", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			return response(r, map[string]any{
				"status": 1,
				"data": map[string]any{
					"info": map[string]any{"type": 4, "name": "Empty list", "count": 0},
					"list": []map[string]any{},
				},
			}), nil
		})
		list, err := s.kugouCode(context.Background(), "40725013")
		if err != nil {
			t.Fatal(err)
		}
		if list.Name != "Empty list" || len(list.Tracks) != 0 {
			t.Fatalf("unexpected list: %#v", list)
		}
	})

	t.Run("empty-inline-fallback-error-returns-err", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "t.kugou.com" {
				return response(r, map[string]any{
					"status": 1,
					"data": map[string]any{
						"info": map[string]any{"type": 4, "name": "Empty", "count": 5, "global_collection_id": "collection_3_606105881_4_0"},
						"list": []map[string]any{},
					},
				}), nil
			}
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("blocked")), Header: make(http.Header), Request: r}, nil
		})
		_, err := s.kugouCode(context.Background(), "40725013")
		if !errors.Is(err, ErrUpstreamBlocked) {
			t.Fatalf("got err=%v, want ErrUpstreamBlocked", err)
		}
	})

	t.Run("inline-partial-fallback-error-warns", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "t.kugou.com" {
				return response(r, map[string]any{
					"status": 1,
					"data": map[string]any{
						"info": map[string]any{"type": 4, "name": "Partial", "count": 5, "global_collection_id": "collection_3_606105881_4_0"},
						"list": regressionSongs("kugou", 1, 2),
					},
				}), nil
			}
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader("rate")), Header: make(http.Header), Request: r}, nil
		})
		list, err := s.kugouCode(context.Background(), "40725013")
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Tracks) != 2 || len(list.Warnings) == 0 {
			t.Fatalf("expected partial tracks with warning, got tracks=%d warnings=%v", len(list.Tracks), list.Warnings)
		}
	})
}

func TestKugouCommonParamsRandomAndFallback(t *testing.T) {
	first := kugouCommonParams()
	second := kugouCommonParams()
	mid1, uuid1 := first.Get("mid"), first.Get("uuid")
	mid2, uuid2 := second.Get("mid"), second.Get("uuid")
	if len(mid1) != 32 || len(uuid1) != 32 {
		t.Fatalf("expected 32-char hex mid/uuid, got mid=%q uuid=%q", mid1, uuid1)
	}
	if mid1 == first.Get("clienttime") || uuid1 == first.Get("clienttime") || mid1 == uuid1 {
		t.Fatalf("mid/uuid should not reuse clienttime or equal each other: %v", first)
	}
	if mid1 == mid2 || uuid1 == uuid2 {
		t.Fatalf("expected distinct random values across calls: %v vs %v", first, second)
	}

	orig := kugouRandRead
	t.Cleanup(func() { kugouRandRead = orig })
	kugouRandRead = func([]byte) (int, error) {
		return 0, errors.New("rand unavailable")
	}
	fallback := kugouRandomHex(16)
	if fallback == "" {
		t.Fatal("expected non-empty fallback hex")
	}
}

func TestKugouDispatchAndResolve(t *testing.T) {
	t.Run("resolve-error-classified", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("blocked")), Header: make(http.Header), Request: r}, nil
		})
		link, err := musicurl.Parse("https://kugou.com/share/zlist.html")
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.kugou(context.Background(), link)
		if !errors.Is(err, ErrUpstreamBlocked) {
			t.Fatalf("got err=%v, want ErrUpstreamBlocked", err)
		}
	})

	t.Run("resolve-succeeds-dispatches", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "kugou.com" {
				return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://www.kugou.com/yy/special/single/12345.html"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			}
			if strings.Contains(r.URL.Path, "/info") {
				return response(r, map[string]any{"status": 1, "data": map[string]any{"specialname": "Resolved", "songcount": 1}}), nil
			}
			return regressionKugouPage(r, 1, regressionSongs("kugou", 1, 1)), nil
		})
		link, err := musicurl.Parse("https://kugou.com/share/zlist.html")
		if err != nil {
			t.Fatal(err)
		}
		list, err := s.kugou(context.Background(), link)
		if err != nil || list.Name != "Resolved" {
			t.Fatalf("got list=%#v err=%v", list, err)
		}
	})

	t.Run("resolve-missing-id", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "kugou.com" {
				return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://www.kugou.com/"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header), Request: r}, nil
		})
		link, err := musicurl.Parse("https://kugou.com/share/zlist.html")
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.kugou(context.Background(), link)
		if !errors.Is(err, ErrInvalidLink) {
			t.Fatalf("got err=%v, want ErrInvalidLink", err)
		}
	})

	t.Run("direct-collection-and-special-and-default", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/info") {
				return response(r, map[string]any{"status": 1, "data": map[string]any{"specialname": "Direct", "songcount": 1}}), nil
			}
			return regressionKugouPage(r, 1, regressionSongs("kugou", 1, 1)), nil
		})
		colLink, err := musicurl.Parse("https://activity.kugou.com/share/index.html?global_specialid=collection_3_606105881_4_0")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.kugou(context.Background(), colLink); err != nil {
			t.Fatalf("collection dispatch failed: %v", err)
		}
		specLink, err := musicurl.Parse("https://www.kugou.com/yy/special/single/12345.html")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.kugou(context.Background(), specLink); err != nil {
			t.Fatalf("special dispatch failed: %v", err)
		}
		if _, err := s.kugou(context.Background(), musicurl.Link{Provider: musicurl.Kugou, Kind: "unknown", ID: "1"}); !errors.Is(err, ErrInvalidLink) {
			t.Fatalf("expected ErrInvalidLink for unknown kind, got %v", err)
		}
	})
}

func TestKugouHelpersAndTrack(t *testing.T) {
	track := (kugouSong{Hash: "h1", Filename: "Artist - Filename Song"}).track()
	if track.Title != "Filename Song" || len(track.Artists) != 1 || track.Artists[0] != "Artist" {
		t.Fatalf("unexpected track from filename: %#v", track)
	}

	if isKugouChallengeHTML([]byte(`{"status":0}`)) {
		t.Fatal("JSON must not be classified as challenge HTML")
	}
	if isKugouChallengeHTML([]byte(`<html><body>hello world</body></html>`)) {
		t.Fatal("plain HTML must not be classified as challenge HTML")
	}
	if !isKugouChallengeHTML([]byte(`  <html><title>Access Denied</title></html>`)) {
		t.Fatal("expected challenge HTML detection")
	}

	for _, tc := range []struct {
		msg  string
		want error
	}{
		{"请求过于频繁", ErrRateLimited},
		{"触发安全验证", ErrUpstreamBlocked},
		{"歌单不存在", ErrNotFound},
		{"歌单未公开", ErrPrivatePlaylist},
	} {
		if err := kugouBusinessError(tc.msg); !errors.Is(err, tc.want) {
			t.Fatalf("msg=%q got=%v want=%v", tc.msg, err, tc.want)
		}
	}
	if err := kugouBusinessError("unknown"); err == nil {
		t.Fatal("expected error for unknown business message")
	}
	if err := kugouBusinessError("playlist size limit exceeded"); errors.Is(err, ErrRateLimited) {
		t.Fatalf("bare 'limit' must not classify as ErrRateLimited: %v", err)
	}

	if !strings.Contains(kugouPageErrorWarning(ErrRateLimited), "频率限制") {
		t.Fatal("missing rate limit warning")
	}
	if !strings.Contains(kugouPageErrorWarning(ErrUpstreamBlocked), "受限") {
		t.Fatal("missing blocked warning")
	}
	if !strings.Contains(kugouPageErrorWarning(ErrNotFound), "不存在") {
		t.Fatal("missing not found warning")
	}
	if !strings.Contains(kugouPageErrorWarning(errors.New("boom")), "未完成") {
		t.Fatal("missing default warning")
	}

	if kugouMatchesPreview(&models.SongList{Tracks: []models.Track{{ID: "a"}}}, nil) {
		t.Fatal("nil candidate must not match preview")
	}
}

func TestKugouPagesErrorClassificationAndDedupe(t *testing.T) {
	t.Run("page1-canceled-after-info-skips-song-fetch", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		pageCalls := 0
		s := testService(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/info") {
				cancel()
				return nil, context.Canceled
			}
			pageCalls++
			return nil, fmt.Errorf("should not fetch page after cancel")
		})
		_, err := s.kugouPages(ctx, "12345", false)
		if !errors.Is(err, context.Canceled) || pageCalls != 0 {
			t.Fatalf("got err=%v pageCalls=%d, want context.Canceled and 0 calls", err, pageCalls)
		}
	})

	t.Run("page1-errors", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status int
			body   string
			want   error
		}{
			{"http-429", http.StatusTooManyRequests, "limit", ErrRateLimited},
			{"http-403", http.StatusForbidden, "deny", ErrUpstreamBlocked},
			{"http-404", http.StatusNotFound, "missing", ErrNotFound},
			{"challenge-html", 200, "<html><body>waf challenge</body></html>", ErrUpstreamBlocked},
			{"bad-json", 200, "not-json", nil},
			{"biz-rate-limit", 200, `{"status":0,"error":"请求过于频繁"}`, ErrRateLimited},
			{"biz-blocked", 200, `{"status":0,"errmsg":"需要安全验证"}`, ErrUpstreamBlocked},
			{"biz-not-found", 200, `{"status":0,"error":"歌单不存在"}`, ErrNotFound},
			{"biz-private", 200, `{"status":0,"error":"歌单未公开"}`, ErrPrivatePlaylist},
			{"biz-generic", 200, `{"status":0,"error":"other"}`, nil},
			{"nil-data", 200, `{"status":1,"data":null}`, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s := testService(func(r *http.Request) (*http.Response, error) {
					if strings.Contains(r.URL.Path, "/info") {
						return response(r, map[string]any{"status": 0}), nil
					}
					return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header), Request: r}, nil
				})
				_, err := s.kugouPages(context.Background(), "12345", false)
				if err == nil {
					t.Fatal("expected error")
				}
				if tc.want != nil && !errors.Is(err, tc.want) {
					t.Fatalf("got err=%v want=%v", err, tc.want)
				}
			})
		}
	})

	t.Run("page2-partial-warnings", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			status  int
			body    string
			wantSub string
		}{
			{"http-429", http.StatusTooManyRequests, "limit", "频率限制"},
			{"http-403", http.StatusForbidden, "deny", "受限"},
			{"http-404", http.StatusNotFound, "missing", "不存在"},
			{"challenge-html", 200, "<html><body>captcha</body></html>", "受限"},
			{"bad-json", 200, "not-json", "未返回后续歌曲"},
			{"biz-rate-limit", 200, `{"status":0,"errmsg":"too many requests"}`, "频率限制"},
			{"biz-generic", 200, `{"status":0,"errmsg":"oops"}`, "未返回后续歌曲"},
			{"nil-data", 200, `{"status":1,"data":null}`, "未返回后续歌曲"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s := testService(func(r *http.Request) (*http.Response, error) {
					if strings.Contains(r.URL.Path, "/info") {
						return response(r, map[string]any{"status": 1, "data": map[string]any{"specialname": "Paged", "songcount": 150}}), nil
					}
					if r.URL.Query().Get("page") == "1" {
						return regressionKugouPage(r, 150, regressionSongs("kugou", 1, 100)), nil
					}
					return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header), Request: r}, nil
				})
				list, err := s.kugouPages(context.Background(), "12345", false)
				if err != nil {
					t.Fatal(err)
				}
				if len(list.Tracks) != 100 || len(list.Warnings) == 0 || !strings.Contains(list.Warnings[0], tc.wantSub) {
					t.Fatalf("got tracks=%d warnings=%v want substr=%q", len(list.Tracks), list.Warnings, tc.wantSub)
				}
			})
		}
	})

	t.Run("page1-count-invariants", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/info") {
				return response(r, map[string]any{"status": 0}), nil
			}
			return regressionKugouPage(r, 3, regressionSongs("kugou", 1, 3)), nil
		})
		list, err := s.kugouPages(context.Background(), "12345", false)
		if err != nil || list.TotalCount != 3 || len(list.Tracks) != 3 {
			t.Fatalf("got list=%#v err=%v", list, err)
		}

		s2 := testService(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/info") {
				return response(r, map[string]any{"status": 0}), nil
			}
			return response(r, map[string]any{"status": 1, "data": map[string]any{"info": regressionSongs("kugou", 1, 2)}}), nil
		})
		list2, err := s2.kugouPages(context.Background(), "12345", false)
		if err != nil || len(list2.Warnings) == 0 {
			t.Fatalf("expected missing total warning, got list=%#v err=%v", list2, err)
		}
	})

	t.Run("page2-duplicate-ids-stops", func(t *testing.T) {
		s := testService(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/info") {
				return response(r, map[string]any{"status": 1, "data": map[string]any{"specialname": "Dup", "songcount": 150}}), nil
			}
			if r.URL.Query().Get("page") == "1" {
				return regressionKugouPage(r, 150, regressionSongs("kugou", 1, 100)), nil
			}
			dups := regressionSongs("kugou", 1, 2)
			dups[0]["songname"] = "Changed title same hash"
			return regressionKugouPage(r, 150, dups), nil
		})
		list, err := s.kugouPages(context.Background(), "12345", false)
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Tracks) != 100 || len(list.Warnings) == 0 || !strings.Contains(list.Warnings[0], "没有返回新的有效歌曲") {
			t.Fatalf("got tracks=%d warnings=%v", len(list.Tracks), list.Warnings)
		}
	})
}
