package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

func DetectFpcalc(customPath string) (string, bool) {
	p := strings.TrimSpace(customPath)
	if p != "" {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, true
		}
	}
	if found, err := exec.LookPath("fpcalc"); err == nil {
		return found, true
	}
	return "", false
}

// LookupAcoustID extracts a Chromaprint audio fingerprint via fpcalc and queries AcoustID.
func LookupAcoustID(ctx context.Context, filePath string, settings model.AppSettings, client *http.Client) ([]model.Candidate, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "声学指纹 (AcoustID)"}

	apiKey := strings.TrimSpace(settings.AcoustIDKey)
	fpPath, ok := DetectFpcalc(settings.FpcalcPath)
	if !ok {
		trace.ErrorCode = "NOT_INSTALLED"
		trace.Detail = "未检测到 fpcalc 工具，已跳过声学指纹"
		trace.ElapsedMs = time.Since(start).Milliseconds()
		return nil, trace
	}
	if apiKey == "" {
		trace.ErrorCode = "NOT_CONFIGURED"
		trace.Detail = "未配置 AcoustID API Key，已跳过声学指纹"
		trace.ElapsedMs = time.Since(start).Milliseconds()
		return nil, trace
	}

	cmd := exec.CommandContext(ctx, fpPath, "-json", filePath)
	out, err := cmd.Output()
	if err != nil {
		trace.ErrorCode = "FPCALC_ERROR"
		trace.Detail = "提取音频指纹失败: " + err.Error()
		trace.ElapsedMs = time.Since(start).Milliseconds()
		return nil, trace
	}

	var fp struct {
		Duration    float64 `json:"duration"`
		Fingerprint string  `json:"fingerprint"`
	}
	if err := json.Unmarshal(out, &fp); err != nil || fp.Fingerprint == "" {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析 fpcalc 输出失败"
		trace.ElapsedMs = time.Since(start).Milliseconds()
		return nil, trace
	}

	form := url.Values{}
	form.Set("client", apiKey)
	form.Set("duration", fmt.Sprintf("%d", int(fp.Duration)))
	form.Set("fingerprint", fp.Fingerprint)
	form.Set("meta", "recordings+releasegroups+compress")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.acoustid.org/v2/lookup", strings.NewReader(form.Encode()))
	if err != nil {
		trace.ErrorCode = "NETWORK_ERROR"
		trace.Detail = err.Error()
		return nil, trace
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		code, msg := ClassifyHTTPError(0, err)
		trace.ErrorCode = code
		trace.Detail = msg
		return nil, trace
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(resp.StatusCode, nil)
		trace.ErrorCode = code
		trace.Detail = msg
		return nil, trace
	}

	var parsed struct {
		Status  string `json:"status"`
		Results []struct {
			Score      float64 `json:"score"`
			Recordings []struct {
				ID       string  `json:"id"`
				Title    string  `json:"title"`
				Duration float64 `json:"duration"`
				Artists  []struct {
					Name string `json:"name"`
				} `json:"artists"`
				ReleaseGroups []struct {
					Title string `json:"title"`
					Type  string `json:"type"`
				} `json:"releasegroups"`
			} `json:"recordings"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析 AcoustID 响应失败"
		return nil, trace
	}

	var cands []model.Candidate
	for _, r := range parsed.Results {
		if r.Score < 0.65 {
			continue
		}
		for _, rec := range r.Recordings {
			if rec.Title == "" {
				continue
			}
			var arts []string
			for _, a := range rec.Artists {
				if a.Name != "" {
					arts = append(arts, a.Name)
				}
			}
			artistStr := strings.Join(arts, " / ")
			album := ""
			for _, rg := range rec.ReleaseGroups {
				if rg.Title != "" {
					album = rg.Title
					if strings.EqualFold(rg.Type, "Album") {
						break
					}
				}
			}
			conf := int(r.Score * 100)
			if conf > 98 {
				conf = 98
			}
			cands = append(cands, model.Candidate{
				ID:         "acoustid:" + rec.ID,
				Label:      fmt.Sprintf("[声学指纹] %s - %s · 《%s》", artistStr, rec.Title, album),
				Source:     "声学指纹 (AcoustID)",
				Confidence: conf,
				DurationMs: int64(rec.Duration * 1000),
				SourceURL:  "https://musicbrainz.org/recording/" + rec.ID,
				MatchNotes: fmt.Sprintf("指纹相似度 %d%%", conf),
				Tags: model.TagFields{
					Title:       rec.Title,
					Artist:      artistStr,
					Album:       album,
					AlbumArtist: artistStr,
				},
			})
		}
	}

	if len(cands) == 0 {
		trace.ErrorCode = "NO_MATCH"
		trace.Detail = "声学指纹未命中高置信度录音"
		return nil, trace
	}
	trace.OK = true
	trace.Detail = fmt.Sprintf("声学指纹直接听歌命中 %d 条录音", len(cands))
	return cands, trace
}
