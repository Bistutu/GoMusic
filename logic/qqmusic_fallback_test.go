package logic

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"GoMusic/internal/musicurl"
	"GoMusic/misc/httputil"
	"GoMusic/misc/models"
)

func TestDecodeQQV8Playlist(t *testing.T) {
	body := `{
		"code": 0,
		"data": {
			"cdlist": [{
				"dissname": "测试歌单",
				"songnum": 2,
				"songlist": [
					{"songid": 123, "songmid": "abc", "songname": "第一首 (Live)", "songorig": "第一首", "singer": [{"name": "歌手甲"}, {"name": "歌手乙"}]},
					{"songid": 456, "songmid": "def", "songname": "第二首", "singer": [{"name": "歌手丙"}]}
				]
			}]
		}
	}`

	list, err := decodeLegacyPlaylist(strings.NewReader(body))
	if err != nil {
		t.Fatalf("decodeLegacyPlaylist() error = %v", err)
	}
	if list.Name != "测试歌单" || list.TotalCount != 2 {
		t.Fatalf("name=%q total=%d", list.Name, list.TotalCount)
	}
	if len(list.Tracks) != 2 || list.Tracks[0].ID != "123" || list.Tracks[0].Title != "第一首" {
		t.Fatalf("unexpected tracks: %#v", list.Tracks)
	}
	if got := strings.Join(list.Tracks[0].Artists, " / "); got != "歌手甲 / 歌手乙" {
		t.Fatalf("artists = %q", got)
	}
}

func TestDecodeQQV8PlaylistError(t *testing.T) {
	for _, body := range []string{
		`{"code":0,"subcode":4000,"msg":"歌单不存在"}`,
		`{"code":0,"data":{"cdlist":[]}}`,
		`{not json`,
	} {
		if _, err := decodeLegacyPlaylist(strings.NewReader(body)); err == nil {
			t.Fatalf("expected error for %s", body)
		}
	}
}

func TestStripQQJSONP(t *testing.T) {
	got, err := stripQQJSONP([]byte(`  callback({"code":0,"cdlist":[]})  `))
	if err != nil {
		t.Fatalf("stripQQJSONP() error = %v", err)
	}
	if string(got) != `{"code":0,"cdlist":[]}` {
		t.Fatalf("payload = %q", string(got))
	}
	if _, err = stripQQJSONP([]byte(`{"code":0}`)); err == nil {
		t.Fatal("expected error for plain JSON")
	}
}

func TestIsEmptyQQPlaylist(t *testing.T) {
	cases := []struct {
		name string
		list *models.SongList
		want bool
	}{
		{"nil", nil, true},
		{"空壳(明文接口死歌单)", &models.SongList{}, true},
		{"仅有名称", &models.SongList{Name: "空歌单"}, false},
		{"有歌曲但无名称", &models.SongList{Tracks: []models.Track{{Title: "歌"}}}, false},
		{"正常歌单", &models.SongList{Name: "测试", TotalCount: 1, Tracks: []models.Track{{Title: "歌"}}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isEmptyQQPlaylist(c.list); got != c.want {
				t.Fatalf("isEmptyQQPlaylist() = %v, want %v", got, c.want)
			}
		})
	}
}

// TestQQMusicDeadPlaylistStillErrors 回归测试：失效/私密歌单即使明文接口返回
// 200 + 空壳，也必须报错而非返回空列表（与基线行为一致）。
// 运行：GOMUSIC_LIVE_TEST=1 go test ./logic -run TestQQMusicDeadPlaylistStillErrors -v
func TestQQMusicDeadPlaylistStillErrors(t *testing.T) {
	if os.Getenv("GOMUSIC_LIVE_TEST") != "1" {
		t.Skip("set GOMUSIC_LIVE_TEST=1 for public upstream smoke tests")
	}
	service := NewService(nil, nil, nil, 10000, 4)
	link, err := musicurl.Parse("https://i.y.qq.com/n2/m/share/details/taoge.html?id=9094523921")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	list, err := service.qqMusic(ctx, link)
	if err == nil {
		t.Fatalf("dead playlist should error, got list: %#v", list)
	}
	if !strings.Contains(err.Error(), "暂时不可访问") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestQQFallbackOrder(t *testing.T) {
	fallbacks := NewService(nil, nil, nil, 10000, 4).qqFallbacks()
	// v8/qzone 单次请求即可返回整份歌单，优先于需要分页的 plain-musicu。
	want := []string{"legacy", "v8-playlist", "qzone-music", "plain-musicu"}
	if len(fallbacks) != len(want) {
		t.Fatalf("fallback count = %d, want %d", len(fallbacks), len(want))
	}
	for i, name := range want {
		if fallbacks[i].name != name {
			t.Fatalf("fallback[%d] = %q, want %q", i, fallbacks[i].name, name)
		}
	}
}

// TestQQFallbackProvidersLive 逐个验证备用接口能返回同一份公开歌单。
// 运行：GOMUSIC_LIVE_TEST=1 go test ./logic -run TestQQFallbackProvidersLive -v
func TestQQFallbackProvidersLive(t *testing.T) {
	if os.Getenv("GOMUSIC_LIVE_TEST") != "1" {
		t.Skip("set GOMUSIC_LIVE_TEST=1 for public upstream smoke tests")
	}
	const id = "7364061065"
	service := NewService(nil, nil, nil, 10000, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// legacy 是原有接口，对部分公开歌单会返回 check privacy error；
	// 这里只验证本次新增的三个备用接口均可独立取到完整歌单。
	for _, fallback := range service.qqFallbacks()[1:] {
		t.Run(fallback.name, func(t *testing.T) {
			list, err := fallback.fetch(ctx, id)
			if err != nil {
				t.Fatalf("%s error = %v", fallback.name, err)
			}
			if list.Name == "" || len(list.Tracks) == 0 {
				t.Fatalf("%s returned empty list: %#v", fallback.name, list)
			}
			t.Logf("name=%q reported=%d fetched=%d first=%q", list.Name, list.TotalCount, len(list.Tracks), list.Tracks[0].Title)
			if len(list.Tracks) < 30 {
				t.Fatalf("%s returned only %d tracks", fallback.name, len(list.Tracks))
			}
		})
	}
}

// blockingTransport 模拟主接口域名故障，用于验证 fallback 是否真正生效。
type blockingTransport struct {
	blockHost string
	base      http.RoundTripper
}

func (t *blockingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == t.blockHost {
		return nil, fmt.Errorf("simulated outage for %s", t.blockHost)
	}
	return t.base.RoundTrip(req)
}

// TestQQMusicPrimaryOutageFallback 模拟 u6 签名接口整体不可用，
// 验证仍能从备用接口拿到完整歌单。
// 运行：GOMUSIC_LIVE_TEST=1 go test ./logic -run TestQQMusicPrimaryOutageFallback -v
func TestQQMusicPrimaryOutageFallback(t *testing.T) {
	if os.Getenv("GOMUSIC_LIVE_TEST") != "1" {
		t.Skip("set GOMUSIC_LIVE_TEST=1 for public upstream smoke tests")
	}
	client := httputil.NewClient(&http.Client{
		Transport: &blockingTransport{blockHost: "u6.y.qq.com", base: http.DefaultTransport},
	})
	service := NewService(client, nil, nil, 10000, 4)
	link, err := musicurl.Parse("https://y.qq.com/n/ryqq/playlist/7364061065")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	list, err := service.qqMusic(ctx, link)
	if err != nil {
		t.Fatalf("primary outage fallback error = %v", err)
	}
	if list.Name == "" || len(list.Tracks) == 0 {
		t.Fatalf("fallback returned empty list: %#v", list)
	}
	t.Logf("fallback name=%q fetched=%d reported=%d first=%q", list.Name, len(list.Tracks), list.TotalCount, list.Tracks[0].Title)
	if len(list.Tracks) < 100 {
		t.Fatalf("fallback returned only %d tracks, want a complete playlist", len(list.Tracks))
	}
}

func TestQQMusicShortCircuitsPermanentPrimaryError(t *testing.T) {
	t.Cleanup(resetQQEndpointBreaker)
	resetQQEndpointBreaker()

	t.Run("http 404 does not hammer platforms or fallbacks", func(t *testing.T) {
		var calls []string
		svc := NewService(httputil.NewClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls = append(calls, r.URL.Host+r.URL.Path)
				return rawResponse(r, http.StatusNotFound, "not found"), nil
			}),
		}), nil, nil, 100, 1)
		_, err := svc.qqMusic(context.Background(), musicurl.Link{Provider: musicurl.QQ, Kind: "playlist", ID: "123"})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("err=%v, want ErrNotFound", err)
		}
		if len(calls) != 1 || !strings.HasPrefix(calls[0], "u6.y.qq.com") {
			t.Fatalf("expected single primary call, got %v", calls)
		}
	})

	t.Run("business code 4000 does not hammer platforms or fallbacks", func(t *testing.T) {
		resetQQEndpointBreaker()
		calls := 0
		svc := testService(func(r *http.Request) (*http.Response, error) {
			calls++
			return rawResponse(r, http.StatusOK, `{"code":4000,"req_0":{"code":4000}}`), nil
		})
		_, err := svc.qqMusic(context.Background(), musicurl.Link{Provider: musicurl.QQ, Kind: "playlist", ID: "123"})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("err=%v, want ErrNotFound", err)
		}
		if calls != 1 {
			t.Fatalf("expected 1 call, got %d", calls)
		}
	})

	t.Run("invalid id returns ErrInvalidLink", func(t *testing.T) {
		svc := testService(func(r *http.Request) (*http.Response, error) {
			t.Fatal("should not call HTTP")
			return nil, nil
		})
		if _, err := svc.qqMusic(context.Background(), musicurl.Link{Provider: musicurl.QQ, Kind: "playlist", ID: "abc"}); !errors.Is(err, ErrInvalidLink) {
			t.Fatalf("err=%v, want ErrInvalidLink", err)
		}
	})
}

func TestQQMusicStopsPlatformLoopOn403And429(t *testing.T) {
	t.Cleanup(resetQQEndpointBreaker)

	for _, tc := range []struct {
		name   string
		status int
		want   error
	}{
		{"403 blocked", http.StatusForbidden, ErrUpstreamBlocked},
		{"429 rate limited", http.StatusTooManyRequests, ErrRateLimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetQQEndpointBreaker()
			primaryCalls := 0
			svc := NewService(httputil.NewClient(&http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.Host == "u6.y.qq.com" {
						primaryCalls++
						return rawResponse(r, tc.status, "blocked"), nil
					}
					return rawResponse(r, tc.status, "blocked"), nil
				}),
			}), nil, nil, 100, 1)
			_, err := svc.qqMusic(context.Background(), musicurl.Link{Provider: musicurl.QQ, Kind: "playlist", ID: "123"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err=%v, want %v", err, tc.want)
			}
			if primaryCalls != 1 {
				t.Fatalf("expected 1 primary call, got %d", primaryCalls)
			}
		})
	}
}

func TestQQEndpointBreakerCooldown(t *testing.T) {
	t.Cleanup(resetQQEndpointBreaker)
	resetQQEndpointBreaker()

	now := time.Now()
	qqBreaker.now = func() time.Time { return now }

	// Non-rate-limit/blocked errors do not trip breaker.
	qqBreaker.recordFailure("u6.y.qq.com", errors.New("generic"))
	qqBreaker.recordFailure("u6.y.qq.com", errors.New("generic"))
	if err := qqBreaker.check("u6.y.qq.com"); err != nil {
		t.Fatalf("generic error should not trip breaker: %v", err)
	}

	// Two 429/403 failures trip breaker.
	qqBreaker.recordFailure("u6.y.qq.com", ErrRateLimited)
	if err := qqBreaker.check("u6.y.qq.com"); err != nil {
		t.Fatalf("single failure should not trip breaker yet: %v", err)
	}
	qqBreaker.recordFailure("u6.y.qq.com", ErrUpstreamBlocked)
	if err := qqBreaker.check("u6.y.qq.com"); !errors.Is(err, ErrUpstreamBlocked) {
		t.Fatalf("expected cooldown error, got %v", err)
	}

	// Primary is skipped while cooling down, falling through directly to healthy fallback.
	primaryHit := false
	svc := testService(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "u6.y.qq.com" {
			primaryHit = true
			return rawResponse(r, http.StatusInternalServerError, "should skip"), nil
		}
		return regressionQQLegacy(r, 1, regressionSongs("qq", 1, 1)), nil
	})
	list, err := svc.qqMusic(context.Background(), musicurl.Link{Provider: musicurl.QQ, Kind: "playlist", ID: "123"})
	if err != nil || primaryHit || len(list.Tracks) != 1 {
		t.Fatalf("expected fallback to succeed without hitting cooled host: hit=%v list=%#v err=%v", primaryHit, list, err)
	}

	// After cooldown expires, host is allowed again.
	now = now.Add(qqBreaker.cooldown + time.Second)
	if err := qqBreaker.check("u6.y.qq.com"); err != nil {
		t.Fatalf("expected cooldown to expire: %v", err)
	}

	// Concurrent safety under -race.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			host := fmt.Sprintf("host-%d.y.qq.com", id%2)
			qqBreaker.recordFailure(host, ErrRateLimited)
			_ = qqBreaker.check(host)
			qqBreaker.recordSuccess(host)
		}(i)
	}
	wg.Wait()
}

func TestQQClassifyBusinessError(t *testing.T) {
	cases := []struct {
		code, sub int
		msg       string
		want      error
	}{
		{0, 1, "check privacy error", ErrPrivatePlaylist},
		{0, 1, "歌单私密", ErrPrivatePlaylist},
		{0, 1, "playlist not found", ErrNotFound},
		{0, 4000, "", ErrNotFound},
		{404, 0, "", ErrNotFound},
		{0, 1, "rate limit exceeded", ErrRateLimited},
		{0, 1, "请求频繁", ErrRateLimited},
		{0, 1, "risk control blocked", ErrUpstreamBlocked},
		{0, 1, "触发风控", ErrUpstreamBlocked},
		{123, 456, "unknown", nil},
	}
	for _, tc := range cases {
		got := classifyQQBusinessError(tc.code, tc.sub, tc.msg)
		if !errors.Is(got, tc.want) {
			t.Fatalf("classifyQQBusinessError(%d, %d, %q) = %v, want %v", tc.code, tc.sub, tc.msg, got, tc.want)
		}
	}
}

func TestQQPagesAndDecodeEdgeCases(t *testing.T) {
	t.Cleanup(resetQQEndpointBreaker)
	resetQQEndpointBreaker()

	t.Run("decodeQQMusicPage errors", func(t *testing.T) {
		for _, body := range []string{
			`{not json`,
			`{"code":1,"req_0":{"code":0,"data":{"dirinfo":{"title":"T"}}}}`,
			`{"code":0,"req_0":{"code":0,"data":{"dirinfo":{"title":""},"songlist":[]}}}`,
		} {
			if _, err := decodeQQMusicPage([]byte(body)); err == nil {
				t.Fatalf("expected error for %s", body)
			}
		}
	})

	t.Run("qqPages edge branches", func(t *testing.T) {
		svc := NewService(nil, nil, nil, 10, 1)
		// Empty page before TotalCount
		_, err := svc.qqPages(context.Background(), 1, func(ctx context.Context, id, begin, count int) (*models.QQMusicResp, error) {
			return decodeQQMusicPage([]byte(`{"code":0,"req_0":{"code":0,"data":{"dirinfo":{"title":"Empty","songnum":2},"songlist":[]}}}`))
		})
		if err == nil || !strings.Contains(err.Error(), "未返回歌曲") {
			t.Fatalf("expected empty page error, got %v", err)
		}

		// MaxSongs 0 returns nil list error
		zeroSvc := &Service{MaxSongs: 0}
		if _, err := zeroSvc.qqPages(context.Background(), 1, nil); err == nil {
			t.Fatal("expected nil list error when MaxSongs=0")
		}

		// Duplicate page fingerprint and song ID 0 -> Mid fallback
		pageCall := 0
		list, err := svc.qqPages(context.Background(), 1, func(ctx context.Context, id, begin, count int) (*models.QQMusicResp, error) {
			pageCall++
			body := `{"code":0,"req_0":{"code":0,"data":{"dirinfo":{"title":"Mid","songnum":2},"songlist":[{"id":0,"mid":"m1","name":"S1","singer":[{"name":"A1"}]}]}}}`
			return decodeQQMusicPage([]byte(body))
		})
		if err == nil || !strings.Contains(err.Error(), "重复分页") || len(list.Tracks) != 1 || list.Tracks[0].ID != "m1" {
			t.Fatalf("unexpected dup page result: list=%#v err=%v", list, err)
		}
	})

	t.Run("qqPage loops on benign decode error and stops on ctx cancel", func(t *testing.T) {
		resetQQEndpointBreaker()
		calls := 0
		svc := testService(func(r *http.Request) (*http.Response, error) {
			calls++
			return rawResponse(r, http.StatusOK, `{"code":1,"req_0":{"code":1}}`), nil
		})
		if _, err := svc.qqPage(context.Background(), 1, 0, 10); err == nil {
			t.Fatal("expected error after platform loop")
		}
		if calls != 7 {
			t.Fatalf("expected 7 platform attempts for non-classified business error, got %d", calls)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := svc.qqPage(ctx, 1, 0, 10); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("qqFallbacks edge cases", func(t *testing.T) {
		resetQQEndpointBreaker()
		svc := testService(func(r *http.Request) (*http.Response, error) {
			return rawResponse(r, http.StatusOK, `callback(not json)`), nil
		})
		if _, err := svc.qqPlainPages(context.Background(), "bad"); err == nil {
			t.Fatal("expected invalid ID error")
		}
		if _, err := svc.qqQzoneMusic(context.Background(), "1"); err == nil {
			t.Fatal("expected JSONP parse error")
		}

		// qqV8Playlist short-circuits on 404
		v8Calls := 0
		v8Svc := NewService(httputil.NewClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				v8Calls++
				return rawResponse(r, http.StatusNotFound, "missing"), nil
			}),
		}), nil, nil, 100, 1)
		if _, err := v8Svc.qqV8Playlist(context.Background(), "1"); !errors.Is(err, ErrNotFound) || v8Calls != 1 {
			t.Fatalf("expected v8 404 short-circuit: calls=%d err=%v", v8Calls, err)
		}

		// qqV8Playlist skips cooled host
		resetQQEndpointBreaker()
		qqBreaker.recordFailure("c.y.qq.com", ErrRateLimited)
		qqBreaker.recordFailure("c.y.qq.com", ErrRateLimited)
		v8AltHit := false
		v8CoolSvc := testService(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "i.y.qq.com" {
				v8AltHit = true
				return regressionQQLegacy(r, 1, regressionSongs("qq", 1, 1)), nil
			}
			t.Fatalf("cooled host c.y.qq.com should be skipped, got %s", r.URL.Host)
			return nil, nil
		})
		list, err := v8CoolSvc.qqV8Playlist(context.Background(), "1")
		if err != nil || !v8AltHit || len(list.Tracks) != 1 {
			t.Fatalf("expected alt host to succeed: alt=%v list=%#v err=%v", v8AltHit, list, err)
		}

		// qqLegacy error & decodeLegacyPlaylist edge cases
		resetQQEndpointBreaker()
		legSvc := NewService(httputil.NewClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return rawResponse(r, http.StatusForbidden, "forbidden"), nil
			}),
		}), nil, nil, 100, 1)
		if _, err := legSvc.qqLegacy(context.Background(), "1"); !errors.Is(err, ErrUpstreamBlocked) {
			t.Fatalf("expected ErrUpstreamBlocked from qqLegacy, got %v", err)
		}
		for _, body := range []string{
			`{"code":0,"cdlist":[{"dissname":"","songnum":0,"songlist":[]}]}`,
			`{"code":0,"cdlist":[{"dissname":"Empty","songnum":5,"songlist":[]}]}`,
			`{"code":1,"subcode":2,"msg":"unknown err"}`,
			`{"code":0,"subcode":4000,"msg":"歌单不存在"}`,
		} {
			if _, err := decodeLegacyPlaylist(strings.NewReader(body)); err == nil {
				t.Fatalf("expected error for %s", body)
			}
		}
		dupBody := `{"code":0,"cdlist":[{"dissname":"Dup","songnum":2,"songlist":[
			{"songid":0,"songmid":"m1","songname":"Same","singer":[{"name":"A"}]},
			{"songid":0,"songmid":"m1","songname":"Same","singer":[{"name":"A"}]},
			{"songid":2,"songmid":"m2","songname":"Same","singer":[{"name":"B"}]}
		]}]}`
		dupList, err := decodeLegacyPlaylist(strings.NewReader(dupBody))
		if err != nil || len(dupList.Tracks) != 2 || dupList.Tracks[0].ID != "m1" || dupList.Tracks[1].ID != "2" {
			t.Fatalf("unexpected dedup result: list=%#v err=%v", dupList, err)
		}
	})

	t.Run("stripQQJSONP invalid inner json", func(t *testing.T) {
		if _, err := stripQQJSONP([]byte(`callback({bad});`)); err == nil {
			t.Fatal("expected invalid JSONP error")
		}
	})

	t.Run("extractPlaylistID errors", func(t *testing.T) {
		if _, err := extractPlaylistID("not a url"); err == nil {
			t.Fatal("expected parse error")
		}
		if _, err := extractPlaylistID("https://music.163.com/playlist?id=1"); err == nil {
			t.Fatal("expected non-QQ error")
		}
	})

	t.Run("remaining qq coverage branches", func(t *testing.T) {
		resetQQEndpointBreaker()
		// qqMusic resolve error
		resSvc := testService(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("resolve failed")
		})
		shortLink, _ := musicurl.Parse("https://c6.y.qq.com/base/fcgi-bin/u?__=bad")
		if _, err := resSvc.qqMusic(context.Background(), shortLink); err == nil {
			t.Fatal("expected resolve error")
		}

		// qqMusic ctx canceled after primary request
		ctx1, cancel1 := context.WithCancel(context.Background())
		c1Svc := testService(func(r *http.Request) (*http.Response, error) {
			cancel1()
			return rawResponse(r, http.StatusOK, `{"code":1}`), nil
		})
		if _, err := c1Svc.qqMusic(ctx1, musicurl.Link{Provider: musicurl.QQ, Kind: "playlist", ID: "1"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after primary, got %v", err)
		}

		// qqMusic ctx canceled after fallback request
		ctx2, cancel2 := context.WithCancel(context.Background())
		c2Svc := testService(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "c.y.qq.com" {
				cancel2()
			}
			return rawResponse(r, http.StatusOK, `{"code":1}`), nil
		})
		if _, err := c2Svc.qqMusic(ctx2, musicurl.Link{Provider: musicurl.QQ, Kind: "playlist", ID: "1"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after fallback, got %v", err)
		}

		// qqMusic ctx canceled before fallback loop
		ctx3, cancel3 := context.WithCancel(context.Background())
		qqBreaker.recordFailure("u6.y.qq.com", ErrRateLimited)
		qqBreaker.recordFailure("u6.y.qq.com", ErrRateLimited)
		cancel3()
		if _, err := c2Svc.qqMusic(ctx3, musicurl.Link{Provider: musicurl.QQ, Kind: "playlist", ID: "1"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled before fallback loop, got %v", err)
		}

		// qqMusic fallback returns err==nil empty shell playlist (hits lines 61-63 via qqLegacy)
		resetQQEndpointBreaker()
		emptyFBSvc := testService(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "c.y.qq.com" {
				return rawResponse(r, http.StatusOK, `{"code":0,"cdlist":[{"dissname":" ","songnum":0,"songlist":[{"songid":0,"songname":""}]}]}`), nil
			}
			return rawResponse(r, http.StatusOK, `{"code":1}`), nil
		})
		if _, err := emptyFBSvc.qqMusic(context.Background(), musicurl.Link{Provider: musicurl.QQ, Kind: "playlist", ID: "1"}); err == nil || !strings.Contains(err.Error(), "返回空的歌单数据") {
			t.Fatalf("expected empty shell fallback error, got %v", err)
		}

		// qqPages: page with different fingerprint but no new unique tracks
		resetQQEndpointBreaker()
		pIdx := 0
		dupTrackSvc := NewService(nil, nil, nil, 10, 1)
		if _, err := dupTrackSvc.qqPages(context.Background(), 1, func(ctx context.Context, id, begin, count int) (*models.QQMusicResp, error) {
			pIdx++
			name := "S1"
			if pIdx > 1 {
				name = "S1-renamed"
			}
			return decodeQQMusicPage([]byte(fmt.Sprintf(`{"code":0,"req_0":{"code":0,"data":{"dirinfo":{"title":"T","songnum":2},"songlist":[{"id":1,"name":%q}]}}}`, name)))
		}); err == nil || !strings.Contains(err.Error(), "没有返回新的有效歌曲") {
			t.Fatalf("expected no-new-tracks error, got %v", err)
		}

		// qqLegacy, qqPlainPage, qqQzoneMusic cooldown + decode errors
		resetQQEndpointBreaker()
		decErrSvc := testService(func(r *http.Request) (*http.Response, error) {
			return rawResponse(r, http.StatusOK, `{bad json`), nil
		})
		if _, err := decErrSvc.qqLegacy(context.Background(), "1"); err == nil {
			t.Fatal("expected qqLegacy decode error")
		}
		if _, err := decErrSvc.qqV8Playlist(context.Background(), "1"); err == nil {
			t.Fatal("expected qqV8Playlist decode error")
		}
		if _, err := decErrSvc.qqQzoneMusic(context.Background(), "1"); err == nil {
			t.Fatal("expected qqQzoneMusic decode error")
		}
		if _, err := decodeLegacyPlaylist(strings.NewReader(`{bad`)); err == nil {
			t.Fatal("expected JSON decode error")
		}
		if _, err := decodeLegacyPlaylist(strings.NewReader(`{"code":0,"cdlist":[]}`)); err == nil {
			t.Fatal("expected empty cdlist error")
		}
		qzoneDecSvc := testService(func(r *http.Request) (*http.Response, error) {
			return rawResponse(r, http.StatusOK, `{"code":0,"cdlist":[]}`), nil
		})
		if _, err := qzoneDecSvc.qqQzoneMusic(context.Background(), "1"); err == nil {
			t.Fatal("expected qqQzoneMusic empty cdlist error")
		}

		for _, h := range []string{"c.y.qq.com", "i.y.qq.com", "u.y.qq.com"} {
			qqBreaker.recordFailure(h, ErrRateLimited)
			qqBreaker.recordFailure(h, ErrRateLimited)
		}
		if _, err := decErrSvc.qqLegacy(context.Background(), "1"); !errors.Is(err, ErrUpstreamBlocked) {
			t.Fatalf("expected qqLegacy cooldown error, got %v", err)
		}
		if _, err := decErrSvc.qqPlainPage(context.Background(), 1, 0, 10); !errors.Is(err, ErrUpstreamBlocked) {
			t.Fatalf("expected qqPlainPage cooldown error, got %v", err)
		}
		if _, err := decErrSvc.qqQzoneMusic(context.Background(), "1"); !errors.Is(err, ErrUpstreamBlocked) {
			t.Fatalf("expected qqQzoneMusic cooldown error, got %v", err)
		}
		cCtx, cCancel := context.WithCancel(context.Background())
		cCancel()
		if _, err := decErrSvc.qqV8Playlist(cCtx, "1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected qqV8Playlist context.Canceled, got %v", err)
		}

		// qqPages count<=0 and empty final page
		emptyPageSvc := NewService(nil, nil, nil, 10, 1)
		gotList, err := emptyPageSvc.qqPages(context.Background(), 1, func(ctx context.Context, id, begin, count int) (*models.QQMusicResp, error) {
			return decodeQQMusicPage([]byte(`{"code":0,"req_0":{"code":0,"data":{"dirinfo":{"title":"OnlyTitle","songnum":0},"songlist":[]}}}`))
		})
		if err != nil || gotList.Name != "OnlyTitle" {
			t.Fatalf("expected title-only playlist to succeed, list=%#v err=%v", gotList, err)
		}
		p2 := 0
		if _, err := emptyPageSvc.qqPages(context.Background(), 1, func(ctx context.Context, id, begin, count int) (*models.QQMusicResp, error) {
			p2++
			if p2 == 1 {
				return decodeQQMusicPage([]byte(`{"code":0,"req_0":{"code":0,"data":{"dirinfo":{"title":"One","songnum":1},"songlist":[{"id":1,"name":"S1"}]}}}`))
			}
			return nil, errors.New("unexpected page 2")
		}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
