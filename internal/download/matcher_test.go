package download

import (
	"testing"

	"github.com/tagflow/music-tag/internal/model"
)

func TestSplitKeywords(t *testing.T) {
	got := SplitKeywords("天黑黑,我不难过,世界末日", "auto")
	if len(got) != 3 || got[0] != "天黑黑" || got[1] != "我不难过" || got[2] != "世界末日" {
		t.Fatalf("unexpected auto split: %#v", got)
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

	c, d := base, base
	c.RemoteID, c.Title, c.Artists = "a", "双生", []string{"甲歌手"}
	d.RemoteID, d.Title, d.Artists = "b", "双生", []string{"乙歌手"}
	_, idx, status = RankCandidates("双生", []model.DownloadCandidate{c, d})
	if status != "ambiguous" || idx != -1 {
		t.Fatalf("expected ambiguous, got status=%s idx=%d", status, idx)
	}

	e, f := base, base
	e.RemoteID, e.Title, e.Artists = "e", "晴天", []string{"周杰伦"}
	f.RemoteID, f.Title, f.Artists = "f", "晴天", []string{"蔡依林"}
	ranked, idx, status = RankCandidates("晴天 周杰伦", []model.DownloadCandidate{e, f})
	if status != "resolved" || idx != 0 || ranked[0].RemoteID != "e" {
		t.Fatalf("artist refinement should resolve 周杰伦, got status=%s idx=%d ranked=%+v", status, idx, ranked)
	}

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
