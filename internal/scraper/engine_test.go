package scraper

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tagflow/music-tag/internal/model"
)

func TestParseQueryFromDirtyChineseFilename(t *testing.T) {
	tr := model.Track{
		FileName:   "01_周杰伦_晴天(无损320k).flac",
		Title:      "01_周杰伦_晴天(无损320k)",
		Artist:     "未知艺人",
		DurationMs: 269000,
	}
	q := ParseQueryFromTrack(tr)
	if q.Artist != "周杰伦" {
		t.Fatalf("expected artist 周杰伦, got %q", q.Artist)
	}
	if q.Title != "晴天" {
		t.Fatalf("expected title 晴天, got %q", q.Title)
	}
	if q.IsLive {
		t.Fatalf("expected IsLive=false")
	}
}

func TestLiveConflictDetection(t *testing.T) {
	tr := model.Track{
		FileName:   "陈奕迅 - 富士山下 (Live 2010).flac",
		Title:      "富士山下 (Live 2010)",
		Artist:     "陈奕迅",
		DurationMs: 278000,
	}
	q := ParseQueryFromTrack(tr)
	if !q.IsLive {
		t.Fatalf("expected IsLive=true")
	}
	studio := model.Candidate{
		DurationMs: 259000,
		Tags: model.TagFields{
			Title:  "富士山下",
			Artist: "陈奕迅",
			Album:  "What's Going On...?",
		},
	}
	live := model.Candidate{
		DurationMs: 277000,
		Tags: model.TagFields{
			Title:  "富士山下 (Live)",
			Artist: "陈奕迅",
			Album:  "DUO 陈奕迅 2010 演唱会",
		},
	}
	scStudio := scoreCandidate(q, studio)
	scLive := scoreCandidate(q, live)
	if scLive <= scStudio {
		t.Fatalf("expected live score (%d) > studio score (%d)", scLive, scStudio)
	}
	reason := detectConflictReason(q, studio, []model.Candidate{studio})
	if reason == "" {
		t.Fatalf("expected non-empty conflict reason for studio match on live track")
	}
}

func TestURLMatching(t *testing.T) {
	ne := NewNeteaseSource(nil)
	if !ne.SupportsURL("https://music.163.com/#/album?id=18907") {
		t.Fatal("netease should support album url")
	}
	if !ne.SupportsURL("https://music.163.com/song?id=186016") {
		t.Fatal("netease should support song url")
	}
	it := NewITunesSource(nil)
	if !it.SupportsURL("https://music.apple.com/cn/album/ye-hui-mei/535785200?i=535785205") {
		t.Fatal("itunes should support apple music url")
	}
	mb := NewMusicBrainzSource(nil)
	if !mb.SupportsURL("https://musicbrainz.org/release/12345678-1234-1234-1234-123456789abc") {
		t.Fatal("mb should support release url")
	}
	qq := NewQQMusicSource(nil)
	if !qq.SupportsURL("https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV") {
		t.Fatal("qq should support songDetail url")
	}
}

func TestDetectFilenameTagMismatch(t *testing.T) {
	// Matching filename and tags -> no mismatch
	if mm, _ := DetectFilenameTagMismatch("01_周杰伦_晴天(无损).flac", "晴天", "周杰伦"); mm {
		t.Fatal("expected matching filename and tag not to be flagged")
	}
	// Generic Track01 filename -> not flagged as wrong name
	if mm, _ := DetectFilenameTagMismatch("Track01.flac", "晴天", "周杰伦"); mm {
		t.Fatal("expected generic Track01 filename not to be flagged")
	}
	// Wrong filename vs real embedded tag -> MUST be flagged
	mm, detail := DetectFilenameTagMismatch("林俊杰 - 江南.flac", "晴天", "周杰伦")
	if !mm || detail == "" {
		t.Fatalf("expected filename/tag mismatch to be detected, got mm=%v detail=%q", mm, detail)
	}
}

func TestAnalyzeTrackWithAIMock(t *testing.T) {
	mockAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices": [{
				"message": {
					"content": "{\"verdict\":\"filename_wrong\",\"reason\":\"时长与内嵌标签一致，文件名疑似写错\",\"suggested_title\":\"晴天\",\"suggested_artist\":\"周杰伦\",\"suggested_album\":\"叶惠美\",\"suggested_genre\":\"华语流行\",\"suggested_file_name\":\"周杰伦 - 晴天\",\"recommended_candidate_idx\":0,\"confidence\":95}"
				}
			}]
		}`))
	}))
	defer mockAI.Close()

	cfg := model.AppSettings{
		AIBaseURL: mockAI.URL,
		AIModel:   "mock-llm",
		AIAPIKey:  "test-key",
	}
	res, tr := AnalyzeTrackWithAI(context.Background(), model.Track{
		FileName:         "错误文件名.flac",
		Title:            "晴天",
		Artist:           "周杰伦",
		FilenameMismatch: true,
	}, nil, cfg, mockAI.Client())
	if !tr.OK || res == nil {
		t.Fatalf("expected AI analysis ok, got tr=%+v res=%+v", tr, res)
	}
	if res.Verdict != "filename_wrong" || res.SuggestedTitle != "晴天" || res.SuggestedFileName != "周杰伦 - 晴天" {
		t.Fatalf("unexpected AI analysis result: %+v", res)
	}
}
