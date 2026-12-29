package scraper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

func IsAIConfigured(cfg model.AppSettings) bool {
	return strings.TrimSpace(cfg.AIBaseURL) != "" && strings.TrimSpace(cfg.AIModel) != ""
}

func buildChatEndpoint(baseURL string) string {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(u, "/chat/completions") {
		return u
	}
	return u + "/chat/completions"
}

func TestAIConnection(ctx context.Context, cfg model.AppSettings, client *http.Client) (string, error) {
	if !IsAIConfigured(cfg) {
		return "", fmt.Errorf("请先填写 AI Base URL 和 Model 名称")
	}
	endpoint := buildChatEndpoint(cfg.AIBaseURL)
	payload := map[string]any{
		"model": cfg.AIModel,
		"messages": []map[string]string{
			{"role": "user", "content": "请只回复：OK"},
		},
		"max_tokens":  16,
		"temperature": 0,
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(cfg.AIAPIKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cfg.AIAPIKey))
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d: %.240s", resp.StatusCode, string(body))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Choices) == 0 {
		return "", fmt.Errorf("响应格式不符合 OpenAI Chat Completions 规范")
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
}

// AnalyzeTrackWithAI uses an OpenAI-compatible LLM to diagnose filename vs metadata conflicts,
// normalize dirty filenames (pinyin/typos/feat/Live), and arbitrate among scraped candidates.
// It NEVER fabricates missing album/year facts—only cleans/arbitrates based on provided evidence.
func AnalyzeTrackWithAI(
	ctx context.Context,
	track model.Track,
	candidates []model.Candidate,
	cfg model.AppSettings,
	client *http.Client,
) (*model.AIAnalysis, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "AI 研判 (" + cfg.AIModel + ")"}

	if !IsAIConfigured(cfg) {
		trace.ErrorCode = "NOT_CONFIGURED"
		trace.Detail = "尚未在设置中配置 AI API"
		return nil, trace
	}

	var candSummaries []map[string]any
	for i, c := range candidates {
		if i >= 6 {
			break
		}
		candSummaries = append(candSummaries, map[string]any{
			"idx":         i,
			"source":      c.Source,
			"title":       c.Tags.Title,
			"artist":      c.Tags.Artist,
			"album":       c.Tags.Album,
			"year":        c.Tags.Year,
			"duration_ms": c.DurationMs,
			"confidence":  c.Confidence,
			"notes":       c.MatchNotes,
		})
	}

	inputObj := map[string]any{
		"file_name":         track.FileName,
		"dir_name":          track.DirName,
		"duration_ms":       track.DurationMs,
		"embedded_title":    track.Title,
		"embedded_artist":   track.Artist,
		"embedded_album":    track.Album,
		"embedded_year":     track.Year,
		"mismatch_detected": track.FilenameMismatch,
		"mismatch_detail":   track.MismatchDetail,
		"scraped_candidates": candSummaries,
	}
	inputJSON, _ := json.MarshalIndent(inputObj, "", "  ")

	systemPrompt := `你是音乐曲库元数据专家。根据提供的音频文件名、所在目录、内嵌标签、实际时长和多源刮削候选，完成以下研判：
1. 判断是否存在冲突：
   - "filename_wrong": 文件名疑似写错/乱码/张冠李戴，内嵌标签和候选更可信；
   - "tags_wrong": 内嵌标签脏乱或错误，文件名/目录和候选更可信；
   - "both_dirty": 文件名和标签都有脏词/拼音/错别字，需要清洗后重新检索；
   - "consistent": 两者一致，仅作规范化建议。
2. 【强制简体中文规范】严禁使用任何繁体中文（Traditional Chinese）！所有中文输出字段（reason、suggested_title、suggested_artist、suggested_album、suggested_genre、suggested_file_name）必须统一使用中国大陆标准简体中文（例如必须写「周杰伦」「十一月的肖邦」「叶惠美」「专辑」，严禁出现「周杰倫」「蕭邦」「葉惠美」「專輯」等繁体字；英文、日文、韩文原名保持原样）。
3. 严禁凭空编造年份或专辑名；如提供了 scraped_candidates：
   - 优先结合实际 duration_ms（时长吻合者优先）从中选出最佳候选 idx（无合适候选则填 -1）；
   - 在时长和版本都匹配的前提下，优先选择简体中文候选（如网易云音乐/QQ音乐），不要把原本的简体中文切换成繁体中文；
   - 如果唯一或最佳匹配的候选本身是繁体中文（如 MusicBrainz / Apple Music 港台版），仍可选中该 idx，但必须在 suggested_title / suggested_artist / suggested_album 中将其转换为标准简体中文输出。
4. 给出简洁简体中文 reason、建议的 clean title / artist / album / genre（常见流派如 华语流行/粤语流行/摇滚/民谣/ACG/纯音乐/Pop/Rock），以及建议规范文件名 suggested_file_name（不含扩展名，且不能包含繁体字）。
请严格只输出一个 JSON 对象，不要包含任何解释文字或 Markdown，字段如下：
{
  "verdict": "filename_wrong|tags_wrong|both_dirty|consistent",
  "reason": "简明简体中文诊断理由",
  "suggested_title": "",
  "suggested_artist": "",
  "suggested_album": "",
  "suggested_genre": "",
  "suggested_file_name": "",
  "recommended_candidate_idx": -1,
  "confidence": 85
}`

	payload := map[string]any{
		"model": cfg.AIModel,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": string(inputJSON)},
		},
		"temperature": 0.1,
	}
	raw, _ := json.Marshal(payload)
	endpoint := buildChatEndpoint(cfg.AIBaseURL)
	pol := RetryPolicy{
		MaxRetries:  minInt(maxInt(cfg.ScrapeMaxRetries, 1), 3),
		BaseBackoff: 2 * time.Second,
		MaxBackoff:  12 * time.Second,
	}
	httpRes, err := DoWithRetry(ctx, client, nil, "AI 研判 ("+cfg.AIModel+")", pol, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if strings.TrimSpace(cfg.AIAPIKey) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cfg.AIAPIKey))
		}
		return req, nil
	}, nil)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		code, msg := ClassifyHTTPError(0, err)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote("AI 请求失败: "+msg, httpRes.Retries)
		trace.RawLog = err.Error()
		return nil, trace
	}
	body := httpRes.Body
	if httpRes.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(httpRes.StatusCode, nil)
		trace.ErrorCode = code
		trace.Detail = appendRetryNote(fmt.Sprintf("AI 返回 HTTP %d (%s)", httpRes.StatusCode, msg), httpRes.Retries)
		trace.RawLog = string(body)
		return nil, trace
	}

	var chatResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &chatResp); err != nil || len(chatResp.Choices) == 0 {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "解析 AI 响应失败"
		trace.RawLog = string(body)
		return nil, trace
	}

	content := extractJSONObject(chatResp.Choices[0].Message.Content)
	var analysis model.AIAnalysis
	if err := json.Unmarshal([]byte(content), &analysis); err != nil {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "AI 返回的内容不是合法 JSON"
		trace.RawLog = chatResp.Choices[0].Message.Content
		return nil, trace
	}
	analysis.Model = cfg.AIModel
	trace.OK = true
	trace.Detail = fmt.Sprintf("研判结论 [%s] (%d%%): %s", analysis.Verdict, analysis.Confidence, analysis.Reason)
	return &analysis, trace
}

func extractJSONObject(s string) string {
	s = strings.TrimSpace(s)
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}
