package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tagflow/music-tag/internal/jobs"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

func TestBatchReviewAndAIAutoSelectAndConcurrencySettings(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(tmp)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Mock OpenAI-compatible server that picks candidate #1 (index 1) for song A, and rejects (-1) for song B
	aiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		userPrompt := ""
		if len(req.Messages) > 1 {
			userPrompt = req.Messages[1].Content
		}
		replyJSON := `{"verdict":"tags_wrong","reason":"候选2时长与原曲完全一致","suggested_title":"晴天","suggested_artist":"周杰伦","recommended_candidate_idx":1,"confidence":92}`
		if strings.Contains(userPrompt, "ambiguous_song") {
			replyJSON = `{"verdict":"both_dirty","reason":"候选专辑均不匹配原文件特征","recommended_candidate_idx":-1,"confidence":45}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": replyJSON}},
			},
		})
	}))
	defer aiMock.Close()

	eng := scraper.NewEngine("")
	jm := jobs.NewManager(st, eng, 2, 15)
	srv := NewServer(st, eng, jm)
	srv.SetAuthEnabled(false)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Seed demo tracks
	resp, err := http.Post(ts.URL+"/api/demo/seed", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("seed demo failed: %v %v", resp, err)
	}
	resp.Body.Close()

	// 2. Save concurrency / delay / retry / AI settings
	cfg := model.DefaultSettings()
	cfg.ScrapeConcurrency = 4
	cfg.ScrapeDelayMs = 800
	cfg.ScrapeMaxRetries = 5
	cfg.AIBaseURL = aiMock.URL + "/v1"
	cfg.AIModel = "mock-llm"
	cfgBytes, _ := json.Marshal(cfg)
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/settings", bytes.NewReader(cfgBytes))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("save settings failed: %v %v", resp, err)
	}
	resp.Body.Close()

	savedCfg, err := st.GetSettings()
	if err != nil || savedCfg.ScrapeConcurrency != 4 || savedCfg.ScrapeDelayMs != 800 || savedCfg.ScrapeMaxRetries != 5 {
		t.Fatalf("settings not persisted properly: %+v err=%v", savedCfg, err)
	}

	// 3. Put 3 tracks into review status with scraped candidates
	tracks, _, err := st.ListTracks(store.TrackFilter{Limit: 10})
	if err != nil || len(tracks) < 3 {
		t.Fatalf("expected >=3 demo tracks, got %d err=%v", len(tracks), err)
	}
	t0, t1, t2 := tracks[0], tracks[1], tracks[2]

	job, items, err := st.CreateBatchJob("模拟待审批次", []string{t0.ID, t1.ID, t2.ID})
	if err != nil {
		t.Fatalf("create batch job: %v", err)
	}
	items[0].Status = "review"
	items[0].Confidence = 82
	items[0].Candidates = []model.Candidate{
		{ID: "c0-1", Source: "网易云音乐", Confidence: 82, Tags: model.TagFields{Title: "晴天 (Live)", Artist: "周杰伦", Album: "演唱会"}},
		{ID: "c0-2", Source: "网易云音乐", Confidence: 79, Tags: model.TagFields{Title: "晴天", Artist: "周杰伦", Album: "叶惠美", Year: "2003", Lyrics: "[00:00.00]故事的小黄花"}},
	}
	_ = st.UpdateJobItem(items[0])
	_ = st.UpdateTrackStatus(t0.ID, "review", "待人工审核", "AMBIGUOUS", "多版本", 82)

	items[1].Status = "review"
	items[1].Confidence = 68
	items[1].Candidates = []model.Candidate{
		{ID: "c1-1", Source: "网易云音乐", Confidence: 68, Tags: model.TagFields{Title: "富士山下", Artist: "陈奕迅", Album: "What's Going On...?"}},
	}
	_ = st.UpdateJobItem(items[1])
	_ = st.UpdateTrackStatus(t1.ID, "review", "待人工审核", "AMBIGUOUS", "低置信度", 68)

	items[2].Status = "review"
	items[2].Confidence = 72
	items[2].Candidates = []model.Candidate{
		{ID: "c2-1", Source: "网易云音乐", Confidence: 72, Tags: model.TagFields{Title: "ambiguous_song", Artist: "Tester"}},
	}
	_ = st.UpdateJobItem(items[2])
	_ = st.UpdateTrackStatus(t2.ID, "review", "待人工审核", "AMBIGUOUS", "需确认", 72)
	_, _ = st.RefreshBatchJobCounts(job.ID, "completed")

	// 4. Test batch-accept with min_confidence=75 on t1 & t2 -> neither >= 75, both skipped; then on t1 with min_confidence=60 -> accepted!
	resp, err = http.Post(ts.URL+"/api/review/batch-accept", "application/json", strings.NewReader(`{"track_ids":["`+t1.ID+`"],"min_confidence":75}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("batch-accept failed: %v %v", resp, err)
	}
	var accRes struct {
		AcceptedCount int `json:"accepted_count"`
		SkippedCount  int `json:"skipped_count"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&accRes)
	resp.Body.Close()
	if accRes.AcceptedCount != 0 || accRes.SkippedCount != 1 {
		t.Fatalf("expected 0 accepted, 1 skipped for min_confidence=75, got %+v", accRes)
	}

	resp, err = http.Post(ts.URL+"/api/review/batch-accept", "application/json", strings.NewReader(`{"track_ids":["`+t1.ID+`"],"min_confidence":60}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("batch-accept 2 failed: %v %v", resp, err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&accRes)
	resp.Body.Close()
	if accRes.AcceptedCount != 1 {
		t.Fatalf("expected 1 accepted for min_confidence=60, got %+v", accRes)
	}
	tr1After, _ := st.GetTrack(t1.ID)
	if tr1After.Status != "staged" || tr1After.Staged == nil || tr1After.Staged.Proposed.Title != "富士山下" {
		t.Fatalf("t1 should be staged with candidate #1, got status=%s staged=%+v", tr1After.Status, tr1After.Staged)
	}

	// 5. Test AI batch review on remaining review tracks (t0 + t2)
	resp, err = http.Post(ts.URL+"/api/jobs/ai-review", "application/json", strings.NewReader(`{"min_confidence":70}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("start ai-review failed: %v %v", resp, err)
	}
	var aiJob model.BatchJob
	_ = json.NewDecoder(resp.Body).Decode(&aiJob)
	resp.Body.Close()
	if aiJob.Total != 2 {
		t.Fatalf("expected ai-review job total=2, got %d", aiJob.Total)
	}

	// Poll until job completes
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := st.GetBatchJob(aiJob.ID)
		if err == nil && j.Status == "completed" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Verify t0 was auto-staged with candidate #2 ("晴天" / "叶惠美") chosen by AI!
	tr0After, _ := st.GetTrack(t0.ID)
	if tr0After.Status != "staged" || tr0After.Staged == nil || tr0After.Staged.Proposed.Album != "叶惠美" {
		t.Fatalf("expected AI to pick candidate #2 (叶惠美) and stage t0, got status=%s staged=%+v", tr0After.Status, tr0After.Staged)
	}

	// Verify t2 stayed in review AND preserved its original candidates!
	tr2After, _ := st.GetTrack(t2.ID)
	if tr2After.Status != "review" {
		t.Fatalf("expected t2 to stay in review, got %s", tr2After.Status)
	}
	if tr2After.LatestJob == nil || len(tr2After.LatestJob.Candidates) != 1 {
		t.Fatalf("expected t2 to preserve its scraped candidates after AI review, got %+v", tr2After.LatestJob)
	}

	// 6. Test batch-dismiss on t2
	resp, err = http.Post(ts.URL+"/api/review/batch-dismiss", "application/json", strings.NewReader(`{"track_ids":["`+t2.ID+`"]}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("batch-dismiss failed: %v %v", resp, err)
	}
	resp.Body.Close()
	tr2Dismissed, _ := st.GetTrack(t2.ID)
	if tr2Dismissed.Status != "idle" {
		t.Fatalf("expected t2 status=idle after dismiss, got %s", tr2Dismissed.Status)
	}
}
