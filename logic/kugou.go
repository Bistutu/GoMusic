package logic

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"GoMusic/internal/musicurl"
	"GoMusic/misc/models"
	"github.com/PuerkitoBio/goquery"
)

const kugouMobileUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 16_5 like Mac OS X) AppleWebKit/605.1.15 Version/16.5 Mobile/15E148 Safari/604.1"

// Public protocol signing constant, not a user credential. Sources: docs/REFERENCES.md.
const kugouSigningKey = "NVPh5oo715z5DIWAeQlhMDsWXXQV4hwt"

// kugouRandRead is a testable seam for crypto/rand.Read. It is a package global,
// so tests overriding it must not call t.Parallel().
var kugouRandRead = rand.Read

func kugouRandomHex(n int) string {
	buf := make([]byte, n)
	if _, err := kugouRandRead(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf)
}

// isKugouChallengeHTML requires both an HTML opening angle bracket and a known
// challenge/WAF marker so plain error pages or JSON payloads are not misclassified.
func isKugouChallengeHTML(body []byte) bool {
	trimmed := strings.ToLower(strings.TrimSpace(string(body)))
	if !strings.HasPrefix(trimmed, "<") {
		return false
	}
	for _, marker := range []string{"captcha", "verify", "challenge", "waf", "access denied", "forbidden", "安全验证", "访问受限", "验证码", "请稍后再试", "防火墙"} {
		if strings.Contains(trimmed, marker) {
			return true
		}
	}
	return false
}

func kugouBusinessError(message string) error {
	switch classifyBusinessMessage(message) {
	case ErrRateLimited:
		return fmt.Errorf("%w: 酷狗接口提示请求过于频繁", ErrRateLimited)
	case ErrUpstreamBlocked:
		return fmt.Errorf("%w: 酷狗接口触发访问限制或验证", ErrUpstreamBlocked)
	case ErrNotFound:
		return fmt.Errorf("%w: 酷狗歌单不存在或已删除", ErrNotFound)
	case ErrPrivatePlaylist:
		return fmt.Errorf("%w: 酷狗歌单未公开", ErrPrivatePlaylist)
	default:
		return fmt.Errorf("酷狗歌单不存在、未公开或接口暂不可用")
	}
}

func kugouPageErrorWarning(err error) string {
	switch {
	case errors.Is(err, ErrRateLimited):
		return "酷狗分页触发请求频率限制，已保留已获取歌曲，请稍后重试"
	case errors.Is(err, ErrUpstreamBlocked):
		return "酷狗分页访问受限或触发验证，已保留已获取歌曲，请稍后重试"
	case errors.Is(err, ErrNotFound):
		return "酷狗后续分页返回不存在，已保留已获取歌曲"
	default:
		return "酷狗分页未完成，请稍后重试"
	}
}

func mergeKugouPlaylist(current, candidate *models.SongList) *models.SongList {
	name := current.Name
	current = preferPlaylist(current, candidate)
	if name != "" {
		current.Name = name
	}
	return current
}

func handleKugouPageError(list *models.SongList, err error, warning string) (*models.SongList, error) {
	if len(list.Tracks) > 0 {
		list.Warnings = append(list.Warnings, warning)
		return list, nil
	}
	return nil, err
}

type kugouSong struct {
	Hash       string `json:"hash"`
	Name       string `json:"name"`
	Songname   string `json:"songname"`
	Filename   string `json:"filename"`
	Singername string `json:"singername"`
	Singers    []struct {
		Name string `json:"name"`
	} `json:"singerinfo"`
}

func (song kugouSong) track() models.Track {
	track := models.Track{ID: song.Hash, Title: song.Songname, Artists: []string{}}
	if track.Title == "" {
		track.Title = song.Name
	}
	if track.Title == "" {
		track.Title = song.Filename
	}
	for _, artist := range song.Singers {
		if artist.Name != "" {
			track.Artists = append(track.Artists, artist.Name)
		}
	}
	if len(track.Artists) == 0 && song.Singername != "" {
		track.Artists = append(track.Artists, song.Singername)
	}
	if len(track.Artists) > 0 {
		for _, separator := range []string{"、", " / ", ", ", "&"} {
			prefix := strings.Join(track.Artists, separator) + " - "
			if strings.HasPrefix(track.Title, prefix) {
				track.Title = strings.TrimPrefix(track.Title, prefix)
				break
			}
		}
	} else if artist, title, ok := strings.Cut(track.Title, " - "); ok {
		track.Title = title
		track.Artists = strings.Split(artist, "、")
	}
	return track
}

func (s *Service) kugou(ctx context.Context, link musicurl.Link) (*models.SongList, error) {
	if link.ID == "" {
		final, err := s.HTTP.Resolve(ctx, link.URL.String(), map[string]string{"User-Agent": kugouMobileUA})
		if err != nil {
			return nil, ClassifyUpstreamError(err)
		}
		resolved, err := musicurl.Parse(final.String())
		if err != nil || resolved.ID == "" {
			return nil, fmt.Errorf("%w: 酷狗分享链接没有可读取的歌单 ID", ErrInvalidLink)
		}
		link = resolved
	}
	switch link.Kind {
	case "code":
		return s.kugouCode(ctx, link.ID)
	case "gcid":
		return s.kugouShare(ctx, link.ID)
	case "collection":
		return s.kugouPages(ctx, link.ID, true)
	case "special":
		return s.kugouPages(ctx, link.ID, false)
	default:
		return nil, fmt.Errorf("%w: 请使用酷狗歌单分享链接", ErrInvalidLink)
	}
}

func (s *Service) kugouCode(ctx context.Context, code string) (*models.SongList, error) {
	// Step 1: Resolve the share code via the public legacy command protocol.
	// Protocol research and source licenses are documented in docs/REFERENCES.md.
	payload, _ := json.Marshal(map[string]any{
		"appid": 1001, "clientver": 9020, "mid": "21511157a05844bd085308bc76ef3343",
		"clienttime": 640612895, "key": "36164c4015e704673c588ee202b9ecb8", "data": code,
	})
	body, _, err := s.HTTP.Do(ctx, http.MethodPost, "https://t.kugou.com/command/", bytes.NewReader(payload), map[string]string{
		"Content-Type": "application/json", "User-Agent": "", "KG-RC": "1", "KG-THash": "network_super_call.cpp:3676261689:379",
	})
	if err != nil {
		return nil, ClassifyUpstreamError(err)
	}
	// Step 2: Validate response shape and playlist type.
	var result struct {
		Status int `json:"status"`
		Data   *struct {
			Info *struct {
				Type       int         `json:"type"`
				Name       string      `json:"name"`
				Count      *int        `json:"count"`
				Collection string      `json:"global_collection_id"`
				ID         json.Number `json:"id"`
			} `json:"info"`
			List []kugouSong `json:"list"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &result) != nil {
		if isKugouChallengeHTML(body) {
			return nil, fmt.Errorf("%w: 酷狗码接口返回了验证页面，请稍后重试", ErrUpstreamBlocked)
		}
		return nil, fmt.Errorf("酷狗码接口返回了无效数据")
	}
	if result.Status != 1 {
		return nil, fmt.Errorf("%w: 酷狗码无效或已过期，请核对后重试", ErrInvalidLink)
	}
	if result.Data == nil || result.Data.Info == nil {
		return nil, fmt.Errorf("酷狗码未返回可读取的歌单信息")
	}
	info := result.Data.Info
	if info.Type != 2 && info.Type != 4 {
		return nil, fmt.Errorf("%w: 请使用公开歌单的酷狗码", ErrInvalidLink)
	}
	// Step 3: Collect inline tracks and return early if they already match the known total.
	list := &models.SongList{Name: info.Name}
	knownTotal := info.Count != nil && *info.Count >= 0
	if knownTotal {
		list.TotalCount = *info.Count
	}
	seen := map[string]bool{}
	for _, song := range result.Data.List {
		appendDistinctTrack(list, song.track(), seen)
	}
	if knownTotal && len(list.Tracks) > list.TotalCount {
		list.Warnings = append(list.Warnings, "酷狗码的歌曲总数与返回内容不一致，请核对结果")
	}
	if knownTotal && len(list.Tracks) > 0 && len(list.Tracks) == list.TotalCount {
		return list, nil
	}
	// Step 4: Expand incomplete inline data via the official collection or special endpoints.
	var candidate *models.SongList
	collection, parseErr := musicurl.Parse("https://activity.kugou.com/share/index.html?global_specialid=" + url.QueryEscape(info.Collection))
	if parseErr == nil && collection.Kind == "collection" && collection.ID != "" {
		candidate, err = s.kugouPages(ctx, collection.ID, true, list.TotalCount)
	} else if id, parseErr := strconv.ParseUint(info.ID.String(), 10, 64); info.Type == 2 && parseErr == nil && id > 0 {
		candidate, err = s.kugouPages(ctx, info.ID.String(), false, list.TotalCount)
	}
	if candidate != nil && err == nil {
		list = preferPlaylist(list, candidate)
		if info.Name != "" {
			list.Name = info.Name
		}
		return list, nil
	}
	// Step 5: Fall back to inline tracks with warnings when expansion fails or is incomplete.
	if err != nil && len(list.Tracks) == 0 {
		return nil, err
	}
	if len(list.Tracks) > 0 {
		if !knownTotal || err != nil {
			list.Warnings = append(list.Warnings, "酷狗码未能确认完整歌单，请核对数量或使用公开分享链接重试")
		}
		return list, nil
	}
	if knownTotal && list.TotalCount == 0 && list.Name != "" {
		return list, nil
	}
	return nil, fmt.Errorf("酷狗码未提供可读取的公开歌单，请使用歌单分享链接重试")
}

func (s *Service) kugouShare(ctx context.Context, id string) (*models.SongList, error) {
	// Step 1: Fetch the mobile share page HTML.
	body, _, err := s.HTTP.Do(ctx, http.MethodGet, "https://m.kugou.com/songlist/"+id+"/", nil, map[string]string{"User-Agent": kugouMobileUA})
	if err != nil {
		return nil, ClassifyUpstreamError(err)
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// Step 2: Extract window.$output metadata and deduplicated preview tracks.
	var list *models.SongList
	var collection string
	var special string
	var owner int64
	doc.Find("script").EachWithBreak(func(_ int, script *goquery.Selection) bool {
		text := script.Text()
		start := strings.Index(text, "window.$output")
		if start < 0 {
			return true
		}
		text = strings.TrimSpace(text[start+len("window.$output"):])
		if !strings.HasPrefix(text, "=") {
			return true
		}
		var payload struct {
			Collection string `json:"global_collection_id"`
			Info       *struct {
				Listinfo struct {
					Name       string      `json:"name"`
					Count      *int        `json:"count"`
					Collection string      `json:"global_collection_id"`
					SpecialID  json.Number `json:"specialid"`
					Owner      json.Number `json:"list_create_userid"`
				} `json:"listinfo"`
				Songs []kugouSong `json:"songs"`
			} `json:"info"`
		}
		if json.NewDecoder(strings.NewReader(strings.TrimSpace(text[1:]))).Decode(&payload) != nil || payload.Info == nil {
			return true
		}
		info := payload.Info
		list = &models.SongList{Name: info.Listinfo.Name}
		if info.Listinfo.Count != nil && *info.Listinfo.Count >= 0 {
			list.TotalCount = *info.Listinfo.Count
		} else {
			list.Warnings = append(list.Warnings, "酷狗未提供歌单总数，请核对导出结果")
		}
		collection = info.Listinfo.Collection
		if collection == "" {
			collection = payload.Collection
		}
		special = info.Listinfo.SpecialID.String()
		owner, _ = info.Listinfo.Owner.Int64()
		seen := map[string]bool{}
		for _, song := range info.Songs {
			appendDistinctTrack(list, song.track(), seen)
		}
		return false
	})
	if list == nil || (list.Name == "" && len(list.Tracks) == 0) {
		if isKugouChallengeHTML(body) {
			return nil, fmt.Errorf("%w: 酷狗分享页返回了验证页面，请稍后重试", ErrUpstreamBlocked)
		}
		return nil, fmt.Errorf("酷狗未返回可读取的公开歌单")
	}
	if list.TotalCount < len(list.Tracks) && len(list.Warnings) == 0 {
		list.Warnings = append(list.Warnings, "酷狗分享页的歌曲总数与预览不一致，请核对导出结果")
	}
	// Step 3: Expand partial previews using official collection or special IDs first.
	preview := list
	if list.TotalCount > len(list.Tracks) || len(list.Warnings) > 0 {
		link, err := musicurl.Parse("https://activity.kugou.com/share/index.html?global_specialid=" + url.QueryEscape(collection))
		if err == nil && link.Kind == "collection" && link.ID != "" {
			candidate, err := s.kugouPages(ctx, link.ID, true, list.TotalCount)
			if err == nil {
				list = mergeKugouPlaylist(list, candidate)
			}
		}
		if list.TotalCount > len(list.Tracks) || len(list.Warnings) > 0 {
			if id, err := strconv.ParseUint(special, 10, 64); err == nil && id > 0 {
				candidate, err := s.kugouPages(ctx, special, false, list.TotalCount)
				if err == nil {
					list = mergeKugouPlaylist(list, candidate)
				}
			}
		}
	}
	// Step 4: Try a verified v3 GCID derivation only if the preview still lacks tracks.
	if list.TotalCount > len(list.Tracks) || len(list.Warnings) > 0 {
		if derived := kugouCollectionFromShare(id, owner); derived != "" && derived != collection {
			candidate, err := s.kugouPages(ctx, derived, true, list.TotalCount)
			// The share trailer is not an authenticated identity. Require the
			// entire visible prefix to match before accepting decoded metadata.
			if err == nil && kugouMatchesPreview(preview, candidate) {
				list = mergeKugouPlaylist(list, candidate)
			}
		}
	}
	// Step 5: Mark unresolved partial results as preview-only with a clear warning.
	if list == preview && (list.TotalCount > len(list.Tracks) || len(list.Warnings) > 0) {
		list.Preview = true
		list.Warnings = append(list.Warnings, "酷狗普通版分享页仅提供部分预览，未获取的歌曲不会计入导出数量；可尝试概念版的歌单分享链接")
	}
	return list, nil
}

// The observed v3 GCID format encodes the owner/list fields in base 35,
// separated by z. Only decode its known zero-tag shape, corroborate the
// owner against official share metadata, then verify the visible songs.
func kugouCollectionFromShare(id string, owner int64) string {
	if owner <= 0 || !strings.HasPrefix(id, "gcid_") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(id, "gcid_"), "z")
	if len(parts) != 4 || parts[0] != "3" || len(parts[3]) != 3 || parts[3][0] != '0' {
		return ""
	}
	var fields [3]uint64
	for i := range fields {
		value, err := strconv.ParseUint(parts[i], 35, 63)
		if err != nil || strconv.FormatUint(value, 35) != parts[i] {
			return ""
		}
		fields[i] = value
	}
	if _, err := strconv.ParseUint(parts[3][1:], 35, 16); err != nil || fields[1] != uint64(owner) || fields[2] == 0 {
		return ""
	}
	return fmt.Sprintf("collection_3_%d_%d_0", fields[1], fields[2])
}

func kugouMatchesPreview(preview, candidate *models.SongList) bool {
	if candidate == nil || len(preview.Tracks) == 0 || len(candidate.Tracks) < len(preview.Tracks) {
		return false
	}
	for i, track := range preview.Tracks {
		if track.ID == "" || !strings.EqualFold(track.ID, candidate.Tracks[i].ID) {
			return false
		}
	}
	return true
}

// kugouSignedParams implements the public H5 parameter signature using Go's standard MD5.
func kugouSignedParams(values url.Values) url.Values {
	// url.Values.Encode sorts keys but escapes values; the signature uses their original values.
	keys := make([]string, 0, len(values))
	for key := range values {
		if key != "signature" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var raw strings.Builder
	raw.WriteString(kugouSigningKey)
	for _, key := range keys {
		raw.WriteString(key)
		raw.WriteByte('=')
		raw.WriteString(values.Get(key))
	}
	raw.WriteString(kugouSigningKey)
	digest := md5.Sum([]byte(raw.String()))
	values.Set("signature", hex.EncodeToString(digest[:]))
	return values
}
func kugouCommonParams() url.Values {
	now := strconv.FormatInt(time.Now().UnixMilli(), 10)
	return url.Values{"srcappid": {"2919"}, "clientver": {"20000"}, "clienttime": {now}, "mid": {kugouRandomHex(16)}, "uuid": {kugouRandomHex(16)}, "dfid": {"-"}}
}
func (s *Service) kugouPages(ctx context.Context, id string, collection bool, knownTotal ...int) (*models.SongList, error) {
	list := &models.SongList{Name: "酷狗歌单"}
	if len(knownTotal) > 0 {
		list.TotalCount = max(0, knownTotal[0])
	}
	// Step 1: Best-effort metadata pre-fetch for name and total song count.
	headers := map[string]string{"User-Agent": kugouMobileUA, "Referer": "https://activity.kugou.com/"}
	var infoURL string
	if collection {
		values := kugouCommonParams()
		values.Set("global_specialid", id)
		values.Set("specialid", "0")
		values.Set("sign", "h5")
		infoURL = "https://mobiles.kugou.com/v5/special/info_v2?" + kugouSignedParams(values).Encode()
	} else {
		infoURL = "https://mobilecdn.kugou.com/api/v3/special/info?specialid=" + id
	}
	if body, _, err := s.HTTP.Do(ctx, http.MethodGet, infoURL, nil, headers); err == nil {
		var metadata struct {
			Status int `json:"status"`
			Data   struct {
				Name  string `json:"specialname"`
				Count int    `json:"songcount"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &metadata) == nil && metadata.Status == 1 {
			if metadata.Data.Name != "" {
				list.Name = metadata.Data.Name
			}
			list.TotalCount = max(list.TotalCount, metadata.Data.Count)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Step 2: Paginate songs while classifying errors, deduplicating IDs, and guarding against loops.
	seen := map[string]bool{}
	seenTracks := map[string]bool{}
	for page := 1; len(list.Tracks) < s.MaxSongs; page++ {
		values := url.Values{"page": {strconv.Itoa(page)}, "pagesize": {"100"}}
		endpoint := "https://mobilecdn.kugou.com/api/v3/special/song"
		if collection {
			for key, value := range kugouCommonParams() {
				values[key] = value
			}
			values.Set("uid", "0")
			values.Set("appid", "1058")
			values.Set("token", "")
			values.Set("type", "0")
			values.Set("module", "playlist")
			values.Set("global_collection_id", id)
			values = kugouSignedParams(values)
			endpoint = "https://pubsongscdn.kugou.com/v2/get_other_list_file"
		} else {
			values.Set("specialid", id)
			values.Set("version", "9108")
			values.Set("area_code", "1")
		}
		body, _, err := s.HTTP.Do(ctx, http.MethodGet, endpoint+"?"+values.Encode(), nil, headers)
		if err != nil {
			err = ClassifyUpstreamError(err)
			return handleKugouPageError(list, err, kugouPageErrorWarning(err))
		}
		var data struct {
			Status int    `json:"status"`
			Error  string `json:"error"`
			ErrMsg string `json:"errmsg"`
			Data   *struct {
				Count *int        `json:"count"`
				Info  []kugouSong `json:"info"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &data) != nil {
			if isKugouChallengeHTML(body) {
				err = fmt.Errorf("%w: 酷狗接口返回了验证页面，请稍后重试", ErrUpstreamBlocked)
				return handleKugouPageError(list, err, kugouPageErrorWarning(err))
			}
			return handleKugouPageError(list, fmt.Errorf("酷狗歌单接口返回了无效数据"), "酷狗未返回后续歌曲")
		}
		if data.Status != 1 {
			msg := data.Error
			if msg == "" {
				msg = data.ErrMsg
			}
			err = kugouBusinessError(msg)
			warning := "酷狗未返回后续歌曲"
			if errors.Is(err, ErrRateLimited) || errors.Is(err, ErrUpstreamBlocked) || errors.Is(err, ErrNotFound) {
				warning = kugouPageErrorWarning(err)
			}
			return handleKugouPageError(list, err, warning)
		}
		if data.Data == nil || data.Data.Info == nil {
			return handleKugouPageError(list, fmt.Errorf("酷狗歌单不存在、未公开或接口暂不可用"), "酷狗未返回后续歌曲")
		}
		if data.Data.Count != nil && *data.Data.Count > list.TotalCount {
			list.TotalCount = *data.Data.Count
		}
		if data.Data.Count == nil && page == 1 && list.TotalCount == 0 {
			list.Warnings = append(list.Warnings, "酷狗未提供歌单总数，请核对导出结果")
		}
		if len(data.Data.Info) == 0 {
			break
		}
		fingerprint, _ := json.Marshal(data.Data.Info)
		if seen[string(fingerprint)] {
			list.Warnings = append(list.Warnings, "酷狗返回重复分页，已停止获取")
			break
		}
		seen[string(fingerprint)] = true
		before := len(list.Tracks)
		for _, song := range data.Data.Info {
			appendDistinctTrack(list, song.track(), seenTracks)
		}
		if len(list.Tracks) == before {
			list.Warnings = append(list.Warnings, "酷狗分页没有返回新的有效歌曲，已停止获取")
			break
		}
		if (list.TotalCount > 0 && len(list.Tracks) >= list.TotalCount) || (list.TotalCount == 0 && len(data.Data.Info) < 100) {
			break
		}
	}
	return list, nil
}
