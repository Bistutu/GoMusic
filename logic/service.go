package logic

import (
	"GoMusic/internal/musicurl"
	"GoMusic/misc/httputil"
	"GoMusic/misc/log"
	"GoMusic/misc/models"
	"GoMusic/misc/utils"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

var ErrInvalidLink = errors.New("invalid playlist link")
var ErrPrivatePlaylist = errors.New("playlist is private")

// Repository stores raw metadata. Storage failures are cache misses, never empty playlists.
type Repository interface {
	Get(context.Context, string, []string) (map[string]models.Track, error)
	Put(context.Context, string, []models.Track) error
}

// ResolveCache stores validated short-link redirect targets only (never track lists).
type ResolveCache interface {
	GetResolve(ctx context.Context, rawURL string) (string, bool, error)
	PutResolve(ctx context.Context, rawURL, targetURL string, ttl time.Duration) error
}

type Service struct {
	HTTP                  *httputil.Client
	Cache, Store          Repository
	ResolveCache          ResolveCache
	ResolveCacheTTL       time.Duration
	MaxSongs, Concurrency int
	fetchGroup            singleflight.Group
}

type Options struct {
	Detailed      bool
	Format, Order string
}

func NewService(client *httputil.Client, cache, store Repository, maxSongs, concurrency int) *Service {
	if client == nil {
		client = httputil.NewClient(nil)
	}
	if maxSongs <= 0 {
		maxSongs = 10000
	}
	if concurrency <= 0 {
		concurrency = 4
	}
	return &Service{HTTP: client, Cache: cache, Store: store, MaxSongs: maxSongs, Concurrency: concurrency}
}

// A preview or legacy endpoint can report a smaller total than the primary
// endpoint. Keep the best result without forgetting songs already known to exist.
func preferPlaylist(current, candidate *models.SongList) *models.SongList {
	if current == nil {
		return candidate
	}
	if candidate == nil {
		return current
	}
	total := max(current.TotalCount, candidate.TotalCount)
	if len(candidate.Tracks) > len(current.Tracks) || (len(candidate.Tracks) == len(current.Tracks) && len(candidate.Warnings) < len(current.Warnings)) {
		current = candidate
	}
	current.TotalCount = total
	return current
}

// Pagination can overlap even when page bodies differ. Use stable IDs, never
// titles: different recordings can have the same name. Unknown IDs stay intact.
func appendDistinctTrack(list *models.SongList, track models.Track, seen map[string]bool) bool {
	if track.Title == "" {
		return false
	}
	if track.ID != "" && track.ID != "0" {
		if seen[track.ID] {
			return false
		}
		seen[track.ID] = true
	}
	list.Tracks = append(list.Tracks, track)
	return true
}

// cloneSongList deep-copies mutable slices so concurrent singleflight callers
// formatting, reversing, or truncating with different Options never race.
func cloneSongList(src *models.SongList) *models.SongList {
	if src == nil {
		return nil
	}
	dst := *src
	if src.Songs != nil {
		dst.Songs = make([]string, len(src.Songs))
		copy(dst.Songs, src.Songs)
	}
	if src.Warnings != nil {
		dst.Warnings = make([]string, len(src.Warnings))
		copy(dst.Warnings, src.Warnings)
	}
	if src.Tracks != nil {
		dst.Tracks = make([]models.Track, len(src.Tracks))
		for i, t := range src.Tracks {
			ct := t
			if t.Artists != nil {
				ct.Artists = make([]string, len(t.Artists))
				copy(ct.Artists, t.Artists)
			}
			dst.Tracks[i] = ct
		}
	}
	return &dst
}

func (s *Service) fetchRaw(ctx context.Context, link musicurl.Link) (*models.SongList, error) {
	switch link.Provider {
	case musicurl.NetEase:
		return s.netEase(ctx, link)
	case musicurl.QQ:
		return s.qqMusic(ctx, link)
	case musicurl.Kugou:
		return s.kugou(ctx, link)
	case musicurl.Qishui:
		return s.qishui(ctx, link)
	case musicurl.Kuwo:
		return s.kuwo(ctx, link)
	case musicurl.Migu:
		return s.migu(ctx, link)
	case musicurl.Qianqian:
		return s.qianqian(ctx, link)
	case musicurl.Bodian:
		return s.bodian(ctx, link)
	default:
		return nil, fmt.Errorf("%w: unsupported provider %s", ErrInvalidLink, link.Provider)
	}
}

func (s *Service) Fetch(ctx context.Context, input string, options Options) (*models.SongList, error) {
	// Step 1: Parse and validate link kind.
	link, err := musicurl.Parse(input)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidLink, err)
	}
	if link.Kind == "track" || link.Kind == "album" || link.Kind == "ranklist" {
		return nil, fmt.Errorf("%w: 目前仅支持获取公开歌单", ErrInvalidLink)
	}

	// Step 2: Resolve short links before computing the singleflight key for providers
	// that use s.resolve directly here (Kugou/Kuwo/Migu/Qianqian/Bodian resolve internally).
	if link.ID == "" {
		switch link.Provider {
		case musicurl.NetEase, musicurl.QQ, musicurl.Qishui:
			link, err = s.resolve(ctx, link)
			if err != nil {
				return nil, err
			}
		}
	}

	// Step 3: Always fetch fresh playlist tracks (never cache full tracklists across
	// sequential requests). Coalesce only simultaneous in-flight requests with a known ID.
	var list *models.SongList
	if link.ID != "" {
		key := link.Provider + ":" + link.Kind + ":" + link.ID
		val, sfErr, _ := s.fetchGroup.Do(key, func() (any, error) {
			return s.fetchRaw(ctx, link)
		})
		if sfErr != nil {
			return nil, sfErr
		}
		list = cloneSongList(val.(*models.SongList))
	} else {
		list, err = s.fetchRaw(ctx, link)
		if err != nil {
			return nil, err
		}
	}

	// Step 4: Normalize, cap, and format the caller's own copy according to options.
	list.Source = link.Provider
	if len(list.Tracks) > s.MaxSongs {
		list.Tracks = list.Tracks[:s.MaxSongs]
		list.Warnings = append(list.Warnings, fmt.Sprintf("达到本次导出上限 %d 首", s.MaxSongs))
	}
	list.SongsCount = len(list.Tracks)
	if list.TotalCount < list.SongsCount {
		list.Warnings = append(list.Warnings, "平台总数未覆盖全部已返回歌曲，已按实际数量修正；结果完整性无法确认")
		list.TotalCount = list.SongsCount
	}
	list.Complete = list.SongsCount == list.TotalCount && len(list.Warnings) == 0
	if !list.Complete && len(list.Warnings) == 0 {
		list.Warnings = append(list.Warnings, fmt.Sprintf("平台显示 %d 首，实际获取 %d 首，部分歌曲可能已下架或受访问限制", list.TotalCount, list.SongsCount))
	}
	if list.Tracks == nil {
		list.Tracks = []models.Track{}
	}
	if list.Warnings == nil {
		list.Warnings = []string{}
	}
	list.Songs = make([]string, 0, len(list.Tracks))
	for _, track := range list.Tracks {
		list.Songs = append(list.Songs, FormatTrack(track, options))
	}
	if options.Order == "reverse" {
		for i, j := 0, len(list.Songs)-1; i < j; i, j = i+1, j-1 {
			list.Songs[i], list.Songs[j] = list.Songs[j], list.Songs[i]
			list.Tracks[i], list.Tracks[j] = list.Tracks[j], list.Tracks[i]
		}
	}
	return list, nil
}

func FormatTrack(track models.Track, options Options) string {
	title := track.Title
	if !options.Detailed {
		title = utils.StandardSongName(title)
	}
	artist := strings.Join(track.Artists, " / ")
	if options.Format == "song" || artist == "" {
		return title
	}
	if options.Format == "singer-song" {
		return artist + " - " + title
	}
	return title + " - " + artist
}

func (s *Service) resolve(ctx context.Context, link musicurl.Link) (musicurl.Link, error) {
	// Step 1: Links that already carry an ID need no redirect resolution.
	if link.ID != "" {
		return link, nil
	}
	rawURL := link.URL.String()

	// Step 2: Check the short-link redirect cache when enabled; re-validate before trusting.
	if s.ResolveCache != nil && s.ResolveCacheTTL > 0 {
		if target, hit, err := s.ResolveCache.GetResolve(ctx, rawURL); err != nil {
			log.Warnf("读取短链缓存失败，继续向上游解析: %v", err)
		} else if hit {
			if resolved, parseErr := musicurl.Parse(target); parseErr == nil && resolved.ID != "" && resolved.Provider == link.Provider && resolved.Kind == "playlist" {
				return resolved, nil
			}
			log.Warnf("短链缓存目标无效，重新向上游解析: %s -> %s", rawURL, target)
		}
	}

	// Step 3: Resolve redirects upstream and verify the target matches the provider playlist.
	final, err := s.HTTP.Resolve(ctx, rawURL, nil)
	if err != nil {
		return link, err
	}
	resolved, err := musicurl.Parse(final.String())
	if err != nil || resolved.ID == "" || resolved.Provider != link.Provider || resolved.Kind != "playlist" {
		return link, fmt.Errorf("%w: 分享链接没有有效歌单 ID", ErrInvalidLink)
	}

	// Step 4: Best-effort cache write of the validated redirect target (never fail the request).
	if s.ResolveCache != nil && s.ResolveCacheTTL > 0 {
		if err := s.ResolveCache.PutResolve(ctx, rawURL, final.String(), s.ResolveCacheTTL); err != nil {
			log.Warnf("写入短链缓存失败: %v", err)
		}
	}
	return resolved, nil
}
