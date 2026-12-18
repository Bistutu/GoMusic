package musicurl

import "testing"

func TestParseKugouCodes(t *testing.T) {
	for _, tc := range []struct{ input, id string }{
		{"40725013", "40725013"},
		{" \n40725013\t", "40725013"},
		{"酷狗码：40725013", "40725013"},
		{"酷狗码 40725013", "40725013"},
		{"Kugou code: 40725013", "40725013"},
		{"酷狗码: 00725013", "00725013"},
		{"1", "1"},
		{"12345678901234567890", "12345678901234567890"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			link, err := Parse(tc.input)
			if err != nil || link.Provider != Kugou || link.Kind != "code" || link.ID != tc.id {
				t.Fatalf("got %#v, %v", link, err)
			}
		})
	}
}

func TestRejectMalformedKugouCodes(t *testing.T) {
	for _, input := range []string{
		"123456789012345678901", "40 725013", "+40725013", "40725013.0", "4e7", "４０７２５０１３",
		"酷狗码：40725013abc", "我的编号是40725013", "https://evil.test/?code=40725013", "酷狗码：https://evil.test/40725013",
	} {
		t.Run(input, func(t *testing.T) {
			if link, err := Parse(input); err == nil {
				t.Fatalf("accepted malformed input %#v", link)
			}
		})
	}
}

func TestOfficialShareLinkTakesPrecedenceOverCodeText(t *testing.T) {
	link, err := Parse("酷狗码：40725013 https://m.kugou.com/songlist/gcid_3zbivkavz4z072/")
	if err != nil || link.Kind != "gcid" || link.ID != "gcid_3zbivkavz4z072" {
		t.Fatalf("got %#v, %v", link, err)
	}
}

func TestKugouQRCodeAndBoundaryValidation(t *testing.T) {
	t.Run("rejects nested non-kugou qrcode url", func(t *testing.T) {
		for _, raw := range []string{
			"https://activity.kugou.com/page/index.html?qrcode=https%3A%2F%2Fevil.test%2Fshare%3Fglobal_specialid%3Dcollection_3_2248574973_2_0",
			"https://activity.kugou.com/page/index.html?qrcode=https%3A%2F%2Fy.qq.com%2Fshare%3Fspecialid%3D546903",
			"https://activity.kugou.com/page/index.html?qrcode=https%3A%2F%2Fevil.test%2Fshare%3Fsrc_cid%3D3z17seve8z2z051",
			"https://activity.kugou.com/page/index.html?qrcode=http%3A%2F%2F%5B%3A%3A1%3Abad",
		} {
			link, err := Parse(raw)
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", raw, err)
			}
			if link.Provider != Kugou || link.Kind != "share" || link.ID != "" {
				t.Fatalf("expected unparsed share link for %q, got %#v", raw, link)
			}
		}
	})

	t.Run("rejects malformed kugou identifiers", func(t *testing.T) {
		for _, raw := range []string{
			"https://activity.kugou.com/share/index.html?global_specialid=collection_3_bad",
			"https://m3ws.kugou.com/share/zlist.html?specialid=0",
			"https://m3ws.kugou.com/share/zlist.html?specialid=not-a-number",
			"https://m2.kugou.com/share/zlist.html?src_cid=short",
			"https://m2.kugou.com/share/zlist.html?src_cid=1234567890123456789012345",
			"https://m2.kugou.com/share/zlist.html?src_cid=invalid_char!",
		} {
			link, err := Parse(raw)
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", raw, err)
			}
			if link.Provider != Kugou || link.Kind != "share" || link.ID != "" {
				t.Fatalf("expected empty share link for %q, got %#v", raw, link)
			}
		}
	})

	t.Run("rejects spoofed kugou hosts and ports", func(t *testing.T) {
		for _, raw := range []string{
			"https://kugou.evil.test/songlist/gcid_3zbivkavz4z072/",
			"https://m2.kugou.com:8443/songlist/gcid_3zbivkavz4z072/",
			"https://user@m3ws.kugou.com/yy/special/single/546903.html",
		} {
			if link, err := Parse(raw); err == nil {
				t.Fatalf("accepted spoofed kugou url %q: %#v", raw, link)
			}
		}
	})
}
