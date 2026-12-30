package download

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

func TestSplitKeywords(t *testing.T) {
	got := SplitKeywords("天黑黑,我不难过,世界末日", "auto")
	if len(got) != 3 || got[0] != "天黑黑" || got[1] != "我不难过" || got[2] != "世界末日" {
		t.Fatalf("unexpected auto split: %#v", got)
	}
	if got[2] != "世界末日" {
		t.Fatalf("unexpected third entry: %#v", got)
	}
	got = SplitKeywords("天黑黑，我不难过；世界末日、世界末日\n  \n", "auto")
	if len(got) != 3 {
		t.Fatalf("expected dedupe/empty handling -> 3, got %#v", got)
	}
	got = SplitKeywords("Hello, Goodbye\nHello, Goodbye", "lines")
	if len(got) != 1 || got[0] != "Hello, Goodbye" {
		t.Fatalf("lines mode must keep commas inside titles, got %#v", got)
	}
	got = SplitKeywords("  A   B  \nA B", "lines")
	if len(got) != 1 || got[0] != "A B" {
		t.Fatalf("whitespace should be normalized for dedupe, got %#v", got)
	}
}

func TestRankCandidates(t *testing.T) {
	base := model.DownloadCandidate{ProviderID: "gdstudio", Source: "netease"}

	// 两个同名原唱结果属于同一歌手 → 自动选搜索排序最靠前者；Live 版本不参与自动选择。
	a, b, live := base, base, base
	a.RemoteID, a.Title, a.Artists, a.Album = "1", "天黑黑", []string{"孙燕姿"}, "我要的幸福"
	b.RemoteID, b.Title, b.Artists, b.Album = "2", "天黑黑", []string{"孙燕姿"}, "My Story"
	live.RemoteID, live.Title, live.Artists, live.Album = "3", "天黑黑 (Live)", []string{"张学友"}, "活出生命Live演唱会"
	ranked, idx, status := RankCandidates("天黑黑", []model.DownloadCandidate{a, b, live})
	if status != "resolved" || idx != 0 || ranked[0].RemoteID != "1" {
		t.Fatalf("expected resolved top original, got status=%s idx=%d ranked=%+v", status, idx, ranked)
	}
	if ranked[0].Score <= ranked[2].Score {
		t.Fatalf("version-suffixed hit should score lower: %+v", ranked)
	}

	// 同名不同歌手且两者都强匹配 → 不自动选择。
	c, d := base, base
	c.RemoteID, c.Title, c.Artists = "a", "双生", []string{"甲歌手"}
	d.RemoteID, d.Title, d.Artists = "b", "双生", []string{"乙歌手"}
	_, idx, status = RankCandidates("双生", []model.DownloadCandidate{c, d})
	if status != "ambiguous" || idx != -1 {
		t.Fatalf("expected ambiguous, got status=%s idx=%d", status, idx)
	}

	// 手动补充的歌手词只应让匹配该歌手的候选成为强候选。
	e, f := base, base
	e.RemoteID, e.Title, e.Artists = "e", "晴天", []string{"周杰伦"}
	f.RemoteID, f.Title, f.Artists = "f", "晴天", []string{"蔡依林"}
	ranked, idx, status = RankCandidates("晴天 周杰伦", []model.DownloadCandidate{e, f})
	if status != "resolved" || idx != 0 || ranked[0].RemoteID != "e" {
		t.Fatalf("artist refinement should resolve 周杰伦, got status=%s idx=%d ranked=%+v", status, idx, ranked)
	}

	// 只有可疑版本或完全不相关的结果，不能悄悄自动下载。
	_, idx, status = RankCandidates("天黑黑", []model.DownloadCandidate{live})
	if status != "ambiguous" || idx != -1 {
		t.Fatalf("expected suspicious-only result to be ambiguous, got status=%s idx=%d", status, idx)
	}
	_, idx, status = RankCandidates("完全不存在", nil)
	if status != "not_found" || idx != -1 {
		t.Fatalf("expected not_found, got status=%s idx=%d", status, idx)
	}
}

func TestRankCandidatesKeepsExactChineseTitle(t *testing.T) {
	base := model.DownloadCandidate{ProviderID: "gdstudio", Source: "netease", Artists: []string{"测试歌手"}}
	x, y := base, base
	x.RemoteID, x.Title = "x", "世界末日"
	y.RemoteID, y.Title = "y", "世界末日 (现场版)"
	_, idx, status := RankCandidates("世界末日", []model.DownloadCandidate{x, y})
	if status != "resolved" || idx != 0 {
		t.Fatalf("expected exact studio title to resolve, got %s/%d", status, idx)
	}
}

func TestRateLimiterSharedWindows(t *testing.T) {
	l := NewRateLimiter([]RateRule{{WindowSeconds: 1, Limit: 2}})
	ctx := context.Background()
	if err := l.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	shortCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := l.Wait(shortCtx); err == nil {
		t.Fatalf("third call should have been rate-limited for the window")
	}
	if time.Since(start) < 300*time.Millisecond {
		t.Fatalf("third call returned too early: %v", time.Since(start))
	}

	longCtx, cancel2 := context.WithTimeout(ctx, 3*time.Second)
	defer cancel2()
	if err := l.Wait(longCtx); err != nil {
		t.Fatalf("slot should open after window: %v", err)
	}
}

func TestRateLimiterPauseBlocksSharedBucket(t *testing.T) {
	l := NewRateLimiter(nil)
	l.Pause(180 * time.Millisecond)
	start := time.Now()
	if err := l.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 140*time.Millisecond {
		t.Fatalf("Pause did not block Wait: elapsed=%v", d)
	}
}

func TestGDStudioProviderTranslatesUpstreamProtocol(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("types") {
		case "search":
			if q.Get("name") == "err" {
				w.Header().Set("Retry-After", "3")
				http.Error(w, "limited", http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":"287749","name":"天黑黑","artist":["孙燕姿"],"album":"同名专辑","pic_id":"p1","lyric_id":"l1","source":"netease"}]`))
		case "url":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"url":"https://example.com/a.mp3","br":"320","size":2048}`))
		case "pic":
			_, _ = w.Write([]byte(`{"url":"https://example.com/p.jpg"}`))
		case "lyric":
			_, _ = w.Write([]byte(`{"lyric":"[00:00.00]你好","tlyric":"[00:00.00]hello"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := NewGDStudioProvider(srv.Client())
	p.baseURL = srv.URL

	cands, perr := p.Search(context.Background(), SearchRequest{Source: "netease", Keyword: "天黑黑", Limit: 3})
	if perr != nil || len(cands) != 1 || cands[0].RemoteID != "287749" || cands[0].Title != "天黑黑" ||
		len(cands[0].Artists) != 1 || cands[0].Artists[0] != "孙燕姿" || cands[0].PicID != "p1" || cands[0].ProviderID != "gdstudio" {
		t.Fatalf("unexpected search translation: cands=%+v err=%v", cands, perr)
	}

	plan, perr := p.Resolve(context.Background(), ResolveRequest{Source: "netease", RemoteID: "287749", QualityID: "320"})
	if perr != nil || plan == nil || plan.Resources[0].URL != "https://example.com/a.mp3" || plan.Audio.BitrateKbps != 320 || plan.Audio.SizeBytes != 2048*1024 {
		t.Fatalf("unexpected resolve translation: %+v err=%v", plan, perr)
	}
	lyr, perr := p.FetchLyrics(context.Background(), "netease", "l1")
	if perr != nil || lyr == nil || !strings.Contains(lyr.Text, "你好") || !strings.Contains(lyr.Translation, "hello") {
		t.Fatalf("unexpected lyric translation: %+v err=%v", lyr, perr)
	}
	pic, perr := p.FetchArtworkURL(context.Background(), "netease", "p1")
	if perr != nil || pic != "https://example.com/p.jpg" {
		t.Fatalf("unexpected pic translation: %q err=%v", pic, perr)
	}

	_, perr = p.Search(context.Background(), SearchRequest{Source: "netease", Keyword: "err"})
	if perr == nil || perr.Kind != ErrRateLimited || perr.RetryAfter != 3*time.Second {
		t.Fatalf("expected normalized 429 rate limit, got %+v", perr)
	}
}
