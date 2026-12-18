package logic

import (
	"GoMusic/internal/musicurl"
	"GoMusic/misc/models"
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeResolveCache struct {
	mu       sync.Mutex
	entries  map[string]string
	getErr   error
	putErr   error
	getCalls int
	putCalls int
	lastTTL  time.Duration
}

func newFakeResolveCache() *fakeResolveCache {
	return &fakeResolveCache{entries: make(map[string]string)}
}

func (f *fakeResolveCache) GetResolve(_ context.Context, rawURL string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getCalls++
	if f.getErr != nil {
		return "", false, f.getErr
	}
	v, ok := f.entries[rawURL]
	return v, ok, nil
}

func (f *fakeResolveCache) PutResolve(_ context.Context, rawURL, targetURL string, ttl time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putCalls++
	f.lastTTL = ttl
	if f.putErr != nil {
		return f.putErr
	}
	f.entries[rawURL] = targetURL
	return nil
}

func TestResolveCacheHitSkipsHTTPResolve(t *testing.T) {
	cache := newFakeResolveCache()
	var resolveCalls atomic.Int32
	var apiCalls atomic.Int32

	service := testService(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "163cn.tv":
			resolveCalls.Add(1)
			return &http.Response{
				StatusCode: 302,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{"Location": []string{"https://music.163.com/playlist?id=8725919816"}},
				Request:    r,
			}, nil
		case "music.163.com":
			if strings.Contains(r.URL.Path, "/api/") {
				apiCalls.Add(1)
				return response(r, map[string]any{
					"code": 200,
					"playlist": map[string]any{
						"name":       "Cached shortlink",
						"trackCount": 2,
						"trackIds":   []map[string]int{{"id": 1}, {"id": 2}},
						"tracks":     regressionSongs("netease", 1, 2),
					},
				}), nil
			}
			resolveCalls.Add(1)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("html")), Header: make(http.Header), Request: r}, nil
		default:
			t.Fatalf("unexpected host: %s", r.URL.Host)
			return nil, nil
		}
	})
	service.ResolveCache = cache
	service.ResolveCacheTTL = 5 * time.Minute

	const shortURL = "https://163cn.tv/zoIxm3"

	// First call: cache miss -> resolves upstream and caches redirect target.
	list1, err := service.Fetch(context.Background(), shortURL, Options{})
	if err != nil || list1.SongsCount != 2 {
		t.Fatalf("first fetch failed: list=%v err=%v", list1, err)
	}
	if resolveCalls.Load() != 2 || apiCalls.Load() != 1 {
		t.Fatalf("after first fetch: resolveCalls=%d apiCalls=%d, want 2, 1", resolveCalls.Load(), apiCalls.Load())
	}
	if cache.getCalls != 1 || cache.putCalls != 1 || cache.lastTTL != 5*time.Minute {
		t.Fatalf("after first fetch: cache get=%d put=%d ttl=%v", cache.getCalls, cache.putCalls, cache.lastTTL)
	}

	// Second call: cache hit -> skips HTTP resolve completely, still fetches fresh tracklist.
	list2, err := service.Fetch(context.Background(), shortURL, Options{})
	if err != nil || list2.SongsCount != 2 {
		t.Fatalf("second fetch failed: list=%v err=%v", list2, err)
	}
	if resolveCalls.Load() != 2 || apiCalls.Load() != 2 {
		t.Fatalf("after second fetch: resolveCalls=%d apiCalls=%d, want 2, 2", resolveCalls.Load(), apiCalls.Load())
	}
	if cache.getCalls != 2 || cache.putCalls != 1 {
		t.Fatalf("after second fetch: cache get=%d put=%d, want 2, 1", cache.getCalls, cache.putCalls)
	}
}

func TestResolveCacheInvalidTargetFallsThrough(t *testing.T) {
	cases := []struct {
		name   string
		target string
	}{
		{"wrong provider", "https://y.qq.com/n/ryqq/playlist/123456"},
		{"non-playlist kind", "https://music.163.com/song?id=123456"},
		{"malformed url", "://bad-url"},
		{"empty target", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := newFakeResolveCache()
			cache.entries["https://163cn.tv/bad"] = tc.target
			var resolveCalls atomic.Int32

			service := testService(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "163cn.tv" {
					resolveCalls.Add(1)
					return &http.Response{
						StatusCode: 302,
						Body:       io.NopCloser(strings.NewReader("")),
						Header:     http.Header{"Location": []string{"https://music.163.com/playlist?id=999"}},
						Request:    r,
					}, nil
				}
				resolveCalls.Add(1)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header), Request: r}, nil
			})
			service.ResolveCache = cache
			service.ResolveCacheTTL = time.Minute

			link, err := musicurl.Parse("https://163cn.tv/bad")
			if err != nil {
				t.Fatalf("parse failed: %v", err)
			}
			resolved, err := service.resolve(context.Background(), link)
			if err != nil {
				t.Fatalf("resolve failed: %v", err)
			}
			if resolved.ID != "999" || resolved.Provider != musicurl.NetEase || resolved.Kind != "playlist" {
				t.Fatalf("unexpected resolved link: %+v", resolved)
			}
			if resolveCalls.Load() == 0 {
				t.Fatalf("expected upstream HTTP resolve on invalid cached target %q", tc.target)
			}
			if cache.entries["https://163cn.tv/bad"] != "https://music.163.com/playlist?id=999" {
				t.Fatalf("expected cache to be overwritten with valid target, got %q", cache.entries["https://163cn.tv/bad"])
			}
		})
	}
}

func TestResolveCacheErrorsDegradeCleanly(t *testing.T) {
	t.Run("read and write errors do not fail request", func(t *testing.T) {
		cache := newFakeResolveCache()
		cache.getErr = errors.New("redis read down")
		cache.putErr = errors.New("redis write down")

		service := testService(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "163cn.tv" {
				return &http.Response{
					StatusCode: 302,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     http.Header{"Location": []string{"https://music.163.com/playlist?id=12345"}},
					Request:    r,
				}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header), Request: r}, nil
		})
		service.ResolveCache = cache
		service.ResolveCacheTTL = time.Minute

		link, err := musicurl.Parse("https://163cn.tv/err")
		if err != nil {
			t.Fatalf("parse failed: %v", err)
		}
		resolved, err := service.resolve(context.Background(), link)
		if err != nil || resolved.ID != "12345" {
			t.Fatalf("expected degraded success, got resolved=%+v err=%v", resolved, err)
		}
		if cache.getCalls != 1 || cache.putCalls != 1 {
			t.Fatalf("expected both get and put attempted, got get=%d put=%d", cache.getCalls, cache.putCalls)
		}
	})

	t.Run("zero TTL bypasses cache", func(t *testing.T) {
		cache := newFakeResolveCache()
		cache.entries["https://163cn.tv/nottl"] = "https://music.163.com/playlist?id=777"
		var resolveCalls atomic.Int32

		service := testService(func(r *http.Request) (*http.Response, error) {
			resolveCalls.Add(1)
			if r.URL.Host == "163cn.tv" {
				return &http.Response{
					StatusCode: 302,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     http.Header{"Location": []string{"https://music.163.com/playlist?id=888"}},
					Request:    r,
				}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header), Request: r}, nil
		})
		service.ResolveCache = cache
		service.ResolveCacheTTL = 0

		link, err := musicurl.Parse("https://163cn.tv/nottl")
		if err != nil {
			t.Fatalf("parse failed: %v", err)
		}
		resolved, err := service.resolve(context.Background(), link)
		if err != nil || resolved.ID != "888" {
			t.Fatalf("expected upstream id 888, got resolved=%+v err=%v", resolved, err)
		}
		if cache.getCalls != 0 || cache.putCalls != 0 {
			t.Fatalf("expected cache bypassed when TTL=0, got get=%d put=%d", cache.getCalls, cache.putCalls)
		}
		if resolveCalls.Load() == 0 {
			t.Fatalf("expected upstream HTTP resolve when TTL=0")
		}
	})
}

func TestSequentialFetchAlwaysFresh(t *testing.T) {
	var count atomic.Int32
	count.Store(2)
	var apiCalls atomic.Int32

	service := testService(func(r *http.Request) (*http.Response, error) {
		apiCalls.Add(1)
		n := int(count.Load())
		trackIDs := make([]map[string]int, 0, n)
		for i := 1; i <= n; i++ {
			trackIDs = append(trackIDs, map[string]int{"id": i})
		}
		return response(r, map[string]any{
			"code": 200,
			"playlist": map[string]any{
				"name":       "Live playlist",
				"trackCount": n,
				"trackIds":   trackIDs,
				"tracks":     regressionSongs("netease", 1, n),
			},
		}), nil
	})

	const url = "https://music.163.com/playlist?id=424242"

	list1, err := service.Fetch(context.Background(), url, Options{})
	if err != nil || list1.SongsCount != 2 {
		t.Fatalf("fetch 1 failed: list=%v err=%v", list1, err)
	}

	// Simulate user adding a song immediately after the first fetch.
	count.Store(3)

	list2, err := service.Fetch(context.Background(), url, Options{})
	if err != nil || list2.SongsCount != 3 {
		t.Fatalf("fetch 2 returned stale tracklist: songs=%d err=%v (want 3)", list2.SongsCount, err)
	}
	if apiCalls.Load() != 2 {
		t.Fatalf("expected 2 upstream fetches for 2 sequential calls, got %d", apiCalls.Load())
	}
}

func TestSingleflightCoalescesAndIsolatesOptions(t *testing.T) {
	var apiCalls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})

	service := testService(func(r *http.Request) (*http.Response, error) {
		if apiCalls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return response(r, map[string]any{
			"code": 200,
			"playlist": map[string]any{
				"name":       "Shared playlist",
				"trackCount": 2,
				"trackIds":   []map[string]int{{"id": 1}, {"id": 2}},
				"tracks": []map[string]any{
					{"id": 1, "name": "Alpha【影视原声】", "ar": []map[string]string{{"name": "Artist A"}}},
					{"id": 2, "name": "Beta", "ar": []map[string]string{{"name": "Artist B"}}},
				},
			},
		}), nil
	})

	const url = "https://music.163.com/playlist?id=555555"
	optsList := []Options{
		{Detailed: true, Format: "song-singer", Order: "normal"},
		{Detailed: true, Format: "singer-song", Order: "reverse"},
		{Detailed: false, Format: "song", Order: "normal"},
		{Detailed: false, Format: "song", Order: "reverse"},
	}

	results := make([]*models.SongList, len(optsList))
	errs := make([]error, len(optsList))
	var wg sync.WaitGroup

	// Start caller 0 first so the upstream request is guaranteed in flight.
	wg.Add(len(optsList))
	go func() {
		defer wg.Done()
		results[0], errs[0] = service.Fetch(context.Background(), url, optsList[0])
	}()
	<-entered

	for i := 1; i < len(optsList); i++ {
		i := i
		go func() {
			defer wg.Done()
			results[i], errs[i] = service.Fetch(context.Background(), url, optsList[i])
		}()
	}

	// Give the remaining goroutines time to join the in-flight singleflight group.
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d failed: %v", i, err)
		}
	}
	if apiCalls.Load() != 1 {
		t.Fatalf("expected 1 coalesced upstream call, got %d", apiCalls.Load())
	}

	wantSongs := [][]string{
		{"Alpha【影视原声】 - Artist A", "Beta - Artist B"},
		{"Artist B - Beta", "Artist A - Alpha【影视原声】"},
		{"Alpha", "Beta"},
		{"Beta", "Alpha"},
	}
	for i, want := range wantSongs {
		if !reflect.DeepEqual(results[i].Songs, want) {
			t.Errorf("caller %d songs=%v, want %v", i, results[i].Songs, want)
		}
	}

	// Mutating caller 0's slices must not affect caller 2's slices.
	results[0].Songs[0] = "MUTATED"
	results[0].Tracks[0].Artists[0] = "MUTATED"
	if results[2].Songs[0] == "MUTATED" || results[2].Tracks[0].Artists[0] == "MUTATED" {
		t.Fatalf("caller slices share backing memory after cloneSongList")
	}
}

func TestCloneSongList(t *testing.T) {
	if cloneSongList(nil) != nil {
		t.Fatal("cloneSongList(nil) must return nil")
	}

	src := &models.SongList{
		Name:       "Original",
		Source:     "netease",
		Songs:      []string{"A - Artist"},
		Tracks:     []models.Track{{ID: "1", Title: "A", Artists: []string{"Artist"}}},
		SongsCount: 1,
		TotalCount: 1,
		Complete:   true,
		Warnings:   []string{"warn"},
	}
	dst := cloneSongList(src)
	if !reflect.DeepEqual(src, dst) {
		t.Fatalf("clone mismatch: got %+v want %+v", dst, src)
	}

	dst.Songs[0] = "changed"
	dst.Warnings[0] = "changed"
	dst.Tracks[0].Title = "changed"
	dst.Tracks[0].Artists[0] = "changed"
	if src.Songs[0] != "A - Artist" || src.Warnings[0] != "warn" || src.Tracks[0].Title != "A" || src.Tracks[0].Artists[0] != "Artist" {
		t.Fatalf("mutating clone affected source: %+v", src)
	}
}
