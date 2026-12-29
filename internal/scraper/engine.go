package scraper

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

type ScrapeOutcome struct {
	Status       string // staged | review | failed
	Confidence   int
	ErrorCode    string
	ErrorMessage string
	ReviewReason string
	RawLog       string
	Traces       []model.SourceTrace
	Candidates   []model.Candidate
	Best         *model.Candidate
	CoverBytes   []byte
	CoverInfo    string
}

type StageCallback func(stage string, traces []model.SourceTrace)

type Engine struct {
	mu          sync.RWMutex
	httpClient  *http.Client
	sources     map[string]Source
	netease     *NeteaseSource
	kugou       *KugouSource
	migu        *MiguSource
	itunes      *ITunesSource
	deezer      *DeezerSource
	mb          *MusicBrainzSource
	qq          *QQMusicSource
	lrclib      *LRCLIBSource
	proxyURL    string
}

func NewEngine(proxyURL string) *Engine {
	e := &Engine{}
	e.Configure(proxyURL)
	return e
}

func (e *Engine) Configure(proxyURL string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.httpClient != nil && e.proxyURL == proxyURL {
		return
	}
	client := NewHTTPClient(proxyURL, 12*time.Second)
	netease := NewNeteaseSource(client)
	kugou := NewKugouSource(client)
	migu := NewMiguSource(client)
	itunes := NewITunesSource(client)
	deezer := NewDeezerSource(client)
	mb := NewMusicBrainzSource(client)
	qq := NewQQMusicSource(client)
	lrclib := NewLRCLIBSource(client)

	e.httpClient = client
	e.proxyURL = proxyURL
	e.netease = netease
	e.kugou = kugou
	e.migu = migu
	e.itunes = itunes
	e.deezer = deezer
	e.mb = mb
	e.qq = qq
	e.lrclib = lrclib
	e.sources = map[string]Source{
		"netease":     netease,
		"kugou":       kugou,
		"migu":        migu,
		"qqmusic":     qq,
		"itunes":      itunes,
		"deezer":      deezer,
		"musicbrainz": mb,
	}
}

// ApplySettings dynamically propagates proxy, per-source pacing interval, and retry count.
func (e *Engine) ApplySettings(settings model.AppSettings) {
	e.Configure(settings.HTTPProxy)
	delay := time.Duration(settings.ScrapeDelayMs) * time.Millisecond
	retries := settings.ScrapeMaxRetries
	if retries < 0 {
		retries = 0
	} else if retries > 6 {
		retries = 6
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.netease != nil {
		e.netease.SetPacing(delay, retries)
	}
	if e.kugou != nil {
		e.kugou.SetPacing(delay, retries)
	}
	if e.migu != nil {
		e.migu.SetPacing(delay, retries)
	}
	if e.itunes != nil {
		e.itunes.SetPacing(delay, retries)
	}
	if e.deezer != nil {
		e.deezer.SetPacing(delay, retries)
	}
	if e.mb != nil {
		e.mb.SetPacing(delay, retries)
	}
	if e.qq != nil {
		e.qq.SetPacing(delay, retries)
	}
	if e.lrclib != nil {
		e.lrclib.SetPacing(delay, retries)
	}
}

// FetchLyricsForCandidate enriches a chosen candidate with synchronized lyrics if missing.
func (e *Engine) FetchLyricsForCandidate(ctx context.Context, track model.Track, cand *model.Candidate, settings model.AppSettings) (string, []model.SourceTrace) {
	e.ApplySettings(settings)
	e.mu.RLock()
	netease := e.netease
	kugou := e.kugou
	migu := e.migu
	lrclib := e.lrclib
	e.mu.RUnlock()

	q := ParseQueryFromTrack(track)
	var traces []model.SourceTrace
	var found string

	if netease != nil {
		lCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		lrc, lTrace := netease.FetchLyrics(lCtx, q, cand, settings.WriteLrcTrans)
		cancel()
		traces = append(traces, lTrace)
		if lrc != "" {
			found = lrc
		}
	}
	if found == "" && kugou != nil {
		lCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		lrc, lTrace := kugou.FetchLyrics(lCtx, q, cand, false)
		cancel()
		traces = append(traces, lTrace)
		if lrc != "" {
			found = lrc
		}
	}
	if found == "" && migu != nil {
		lCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		lrc, lTrace := migu.FetchLyrics(lCtx, q, cand, false)
		cancel()
		traces = append(traces, lTrace)
		if lrc != "" {
			found = lrc
		}
	}
	if found == "" && lrclib != nil {
		lCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		lrc, lTrace := lrclib.FetchLyrics(lCtx, q, cand, false)
		cancel()
		traces = append(traces, lTrace)
		if lrc != "" {
			found = lrc
		}
	}
	if found != "" && settings.AutoSimplified {
		found = ConvertLyricsToSimplified(found)
	}
	return found, traces
}

func makeFieldSet(fields []string) map[string]bool {
	if len(fields) == 0 {
		return nil // nil means all fields enabled
	}
	m := make(map[string]bool, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(strings.ToLower(f))
		if f != "" {
			m[f] = true
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func wantField(set map[string]bool, field string) bool {
	if set == nil {
		return true
	}
	return set[field]
}

func isLyricsOnlyFields(set map[string]bool) bool {
	return set != nil && len(set) == 1 && set["lyrics"]
}

func (e *Engine) ScrapeTrack(ctx context.Context, track model.Track, settings model.AppSettings, preferredSources []string, scrapeFields []string, onStage StageCallback) ScrapeOutcome {
	e.ApplySettings(settings)
	e.mu.RLock()
	sourcesMap := e.sources
	netease := e.netease
	kugou := e.kugou
	migu := e.migu
	lrclib := e.lrclib
	e.mu.RUnlock()

	fieldSet := makeFieldSet(scrapeFields)
	q := ParseQueryFromTrack(track)
	isMismatch, mismatchDetail := DetectFilenameTagMismatch(track.FileName, track.Title, track.Artist)
	traces := make([]model.SourceTrace, 0, 8)
	emit := func(stage string) {
		if onStage != nil {
			cp := append([]model.SourceTrace(nil), traces...)
			onStage(stage, cp)
		}
	}

	// Fast surgical path: when user explicitly chose ONLY "lyrics", query lyrics sources directly
	// without hitting Apple Music / MusicBrainz / QQ Music or downloading covers.
	if isLyricsOnlyFields(fieldSet) {
		emit("定向检索同步 LRC 歌词")
		lyricsTimeout := time.Duration(12+settings.ScrapeMaxRetries*5) * time.Second
		var lyrics string
		var lrcSource string
		if netease != nil {
			lCtx, cancel := context.WithTimeout(ctx, lyricsTimeout)
			lrc, lTrace := netease.FetchLyrics(lCtx, q, nil, settings.WriteLrcTrans)
			cancel()
			traces = append(traces, lTrace)
			if lrc != "" {
				lyrics = lrc
				lrcSource = "网易云歌词"
			}
		}
		if lyrics == "" && kugou != nil {
			lCtx, cancel := context.WithTimeout(ctx, lyricsTimeout)
			lrc, lTrace := kugou.FetchLyrics(lCtx, q, nil, false)
			cancel()
			traces = append(traces, lTrace)
			if lrc != "" {
				lyrics = lrc
				lrcSource = "酷狗歌词"
			}
		}
		if lyrics == "" && migu != nil {
			lCtx, cancel := context.WithTimeout(ctx, lyricsTimeout)
			lrc, lTrace := migu.FetchLyrics(lCtx, q, nil, false)
			cancel()
			traces = append(traces, lTrace)
			if lrc != "" {
				lyrics = lrc
				lrcSource = "咪咕歌词"
			}
		}
		if lyrics == "" && lrclib != nil {
			lCtx, cancel := context.WithTimeout(ctx, lyricsTimeout)
			lrc, lTrace := lrclib.FetchLyrics(lCtx, q, nil, false)
			cancel()
			traces = append(traces, lTrace)
			if lrc != "" {
				lyrics = lrc
				lrcSource = "LRCLIB 歌词"
			}
		}
		if strings.TrimSpace(lyrics) == "" {
			return ScrapeOutcome{
				Status:       "failed",
				ErrorCode:    "NO_MATCH",
				ErrorMessage: "未从网易云、酷狗、咪咕或 LRCLIB 找到匹配歌词",
				RawLog:       collectRawLogs(traces),
				Traces:       traces,
				Candidates:   []model.Candidate{},
			}
		}
		if settings.AutoSimplified {
			lyrics = ConvertLyricsToSimplified(lyrics)
		}
		best := model.Candidate{
			ID:         "lyrics:" + track.ID,
			Label:      fmt.Sprintf("%s - %s (仅歌词)", track.Artist, track.Title),
			Source:     lrcSource,
			Confidence: 95,
			Tags: model.TagFields{
				Title:       track.Title,
				Artist:      track.Artist,
				Album:       track.Album,
				AlbumArtist: track.AlbumArtist,
				Year:        track.Year,
				TrackNumber: track.TrackNumber,
				DiscNumber:  track.DiscNumber,
				Genre:       track.Genre,
				Lyrics:      lyrics,
			},
		}
		return ScrapeOutcome{
			Status:     "staged",
			Confidence: 95,
			Traces:     traces,
			Candidates: []model.Candidate{best},
			Best:       &best,
		}
	}

	emit("解析文件名与已有标签")

	order := preferredSources
	if len(order) == 0 {
		order = settings.SourcesOrder
	}
	if len(order) == 0 {
		order = model.DefaultSettings().SourcesOrder
	}

	// Filter to metadata search sources
	var metaSources []Source
	for _, name := range order {
		if src, ok := sourcesMap[name]; ok {
			metaSources = append(metaSources, src)
		}
	}
	if len(metaSources) == 0 {
		metaSources = []Source{sourcesMap["netease"], sourcesMap["itunes"], sourcesMap["musicbrainz"]}
	}

	var allCands []model.Candidate
	rateLimitCount := 0
	timeoutCount := 0
	networkErrCount := 0

	// Optional Acoustic Fingerprint when tags are missing or conflict strongly
	if settings.AcoustIDKey != "" && (isMismatch || q.Artist == "" || strings.HasPrefix(strings.ToLower(q.Title), "track")) {
		if _, hasFP := DetectFpcalc(settings.FpcalcPath); hasFP {
			emit("提取声学指纹 (AcoustID)")
			fpCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			fpCands, fpTrace := LookupAcoustID(fpCtx, track.FilePath, settings, e.httpClient)
			cancel()
			traces = append(traces, fpTrace)
			allCands = append(allCands, fpCands...)
		}
	}

	// Per-source timeout leaves room for rate-limit backoff & retries
	perSourceTimeout := time.Duration(12+settings.ScrapeMaxRetries*8) * time.Second
	if perSourceTimeout > 40*time.Second {
		perSourceTimeout = 40 * time.Second
	}

	// Query metadata sources sequentially with retry-aware per-source timeout so traces stream clearly
	for _, src := range metaSources {
		if ctx.Err() != nil {
			break
		}
		emit("检索 " + src.DisplayName())
		sCtx, cancel := context.WithTimeout(ctx, perSourceTimeout)
		cands, tr := src.Search(sCtx, q)
		cancel()

		traces = append(traces, tr)
		emit("已检索 " + src.DisplayName())

		switch tr.ErrorCode {
		case "RATE_LIMIT":
			rateLimitCount++
		case "TIMEOUT":
			timeoutCount++
		case "NETWORK_ERROR":
			networkErrCount++
		}

		for i := range cands {
			if settings.AutoSimplified {
				NormalizeCandidateSimplified(&cands[i])
			}
			cands[i].Confidence = scoreCandidate(q, cands[i])
			cands[i].MatchNotes = buildMatchNotes(q, cands[i])
			if isMismatch {
				cands[i].MatchNotes = "标签线索 · " + cands[i].MatchNotes
			}
			allCands = append(allCands, cands[i])
		}

		// Dual-cue cross-check when filename contradicts embedded tags: also search by filename cue
		if isMismatch && ctx.Err() == nil {
			fq := BuildFilenameCueQuery(track)
			if NormalizeForMatch(fq.Title) != "" && NormalizeForMatch(fq.Title) != NormalizeForMatch(q.Title) {
				fCtx, fCancel := context.WithTimeout(ctx, 8*time.Second)
				fCands, fTr := src.Search(fCtx, fq)
				fCancel()
				fTr.Source = src.DisplayName() + " (文件名线索)"
				traces = append(traces, fTr)
				for i := range fCands {
					if settings.AutoSimplified {
						NormalizeCandidateSimplified(&fCands[i])
					}
					fCands[i].Confidence = scoreCandidate(fq, fCands[i])
					fCands[i].MatchNotes = "文件名线索 · " + buildMatchNotes(fq, fCands[i])
					allCands = append(allCands, fCands[i])
				}
			}
		}

		// Fast path: if not conflicting and we already have ultra-confident match + hi-res cover, stop early
		if !isMismatch && hasUltraMatch(allCands) && hasHighResCover(allCands) {
			break
		}
	}

	// Optional AI Auto-Assist when enabled and track has no match or filename/tag conflict
	if settings.AIAutoAssist && IsAIConfigured(settings) && (len(allCands) == 0 || isMismatch) && ctx.Err() == nil {
		emit("调用 AI 研判脏名与冲突")
		aiCtx, aiCancel := context.WithTimeout(ctx, 18*time.Second)
		aiRes, aiTrace := AnalyzeTrackWithAI(aiCtx, track, allCands, settings, e.httpClient)
		aiCancel()
		traces = append(traces, aiTrace)
		if aiRes != nil && aiRes.SuggestedTitle != "" && len(allCands) == 0 {
			aiQ := q
			aiQ.Title = aiRes.SuggestedTitle
			if aiRes.SuggestedArtist != "" {
				aiQ.Artist = aiRes.SuggestedArtist
			}
			for _, src := range metaSources[:minInt(2, len(metaSources))] {
				sCtx, sCancel := context.WithTimeout(ctx, 8*time.Second)
				cands, tr := src.Search(sCtx, aiQ)
				sCancel()
				tr.Source = src.DisplayName() + " (AI清洗词)"
				traces = append(traces, tr)
				for i := range cands {
					cands[i].Confidence = scoreCandidate(aiQ, cands[i])
					cands[i].MatchNotes = "AI清洗线索 · " + buildMatchNotes(aiQ, cands[i])
					allCands = append(allCands, cands[i])
				}
			}
		}
	}

	if len(allCands) == 0 {
		code := "NO_MATCH"
		msg := "所有已启用音源均未找到可靠匹配，可粘贴专辑/单曲链接定向抓取"
		if ctx.Err() != nil {
			code = "TIMEOUT"
			msg = "单曲刮削总超时，已熔断跳过"
		} else if rateLimitCount > 0 && rateLimitCount >= len(metaSources)/2 {
			code = "RATE_LIMIT"
			msg = "音源触发限流/风控，请切换备用源重试或在设置中配置代理"
		} else if timeoutCount > 0 && timeoutCount == len(metaSources) {
			code = "TIMEOUT"
			msg = "全部音源请求超时，请检查网络连接或代理配置"
		} else if networkErrCount > 0 && networkErrCount == len(metaSources) {
			code = "NETWORK_ERROR"
			msg = "网络不可达，请检查网络或代理设置"
		}
		return ScrapeOutcome{
			Status:       "failed",
			ErrorCode:    code,
			ErrorMessage: msg,
			RawLog:       collectRawLogs(traces),
			Traces:       traces,
			Candidates:   []model.Candidate{},
		}
	}

	// Sort candidates by confidence desc
	sort.Slice(allCands, func(i, j int) bool {
		if allCands[i].Confidence != allCands[j].Confidence {
			return allCands[i].Confidence > allCands[j].Confidence
		}
		// Tie-break: prefer candidate with year + cover
		return completenessScore(allCands[i]) > completenessScore(allCands[j])
	})

	// Deduplicate similar candidates for clean UI presentation
	deduped := deduplicateCandidates(allCands, 5)
	best := deduped[0]

	// Field-level fusion: enrich best candidate with hi-res cover from Apple Music / others if missing or lower priority
	emit("字段级融合（高分封面与发行信息）")
	fused := fuseFields(best, allCands)

	// Fetch lyrics only when lyrics field is requested (Netease -> Kugou -> Migu -> LRCLIB)
	var lyrics string
	if wantField(fieldSet, "lyrics") {
		emit("拉取同步 LRC 歌词")
		lyricsTimeout := time.Duration(10+settings.ScrapeMaxRetries*4) * time.Second
		if netease != nil {
			lCtx, cancel := context.WithTimeout(ctx, lyricsTimeout)
			lrc, lTrace := netease.FetchLyrics(lCtx, q, &fused, settings.WriteLrcTrans)
			cancel()
			traces = append(traces, lTrace)
			if lrc != "" {
				lyrics = lrc
			}
		}
		if lyrics == "" && kugou != nil {
			lCtx, cancel := context.WithTimeout(ctx, lyricsTimeout)
			lrc, lTrace := kugou.FetchLyrics(lCtx, q, &fused, false)
			cancel()
			traces = append(traces, lTrace)
			if lrc != "" {
				lyrics = lrc
			}
		}
		if lyrics == "" && migu != nil {
			lCtx, cancel := context.WithTimeout(ctx, lyricsTimeout)
			lrc, lTrace := migu.FetchLyrics(lCtx, q, &fused, false)
			cancel()
			traces = append(traces, lTrace)
			if lrc != "" {
				lyrics = lrc
			}
		}
		if lyrics == "" && lrclib != nil {
			lCtx, cancel := context.WithTimeout(ctx, lyricsTimeout)
			lrc, lTrace := lrclib.FetchLyrics(lCtx, q, &fused, false)
			cancel()
			traces = append(traces, lTrace)
			if lrc != "" {
				lyrics = lrc
			}
		}
		if lyrics != "" {
			if settings.AutoSimplified {
				lyrics = ConvertLyricsToSimplified(lyrics)
			}
			fused.Tags.Lyrics = lyrics
			deduped[0].Tags.Lyrics = lyrics
		}
	}

	// Download & verify cover art dimensions only when cover field is requested
	var coverBytes []byte
	var coverInfo string
	if wantField(fieldSet, "cover") && fused.CoverURL != "" {
		emit("下载并校验封面画质")
		cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		imgBytes, info, cTrace := e.DownloadCover(cCtx, fused.CoverURL, settings.MinCoverSize)
		cancel()
		traces = append(traces, cTrace)
		if len(imgBytes) > 0 {
			coverBytes = imgBytes
			coverInfo = info
			fused.Tags.CoverInfo = info
			deduped[0].Tags.CoverInfo = info
		}
	}

	deduped[0] = fused

	// If user explicitly asked ONLY for cover and none could be downloaded, report clearly instead of staging a no-op
	if fieldSet != nil && len(fieldSet) == 1 && fieldSet["cover"] && len(coverBytes) == 0 {
		return ScrapeOutcome{
			Status:       "failed",
			Confidence:   fused.Confidence,
			ErrorCode:    "NO_MATCH",
			ErrorMessage: "已匹配到曲目但未能下载到可用封面，可手动上传封面或贴链接抓取",
			RawLog:       collectRawLogs(traces),
			Traces:       traces,
			Candidates:   deduped,
		}
	}

	// Evaluate confidence & conflict detection
	thresh := settings.AutoStageThresh
	if thresh <= 0 {
		thresh = 85
	}

	reviewReason := detectConflictReason(q, fused, deduped)
	if isMismatch && reviewReason == "" {
		reviewReason = mismatchDetail + "；已用双线索交叉检索，请核对下方候选与实际试听后确认。"
	}
	if fused.Confidence < 50 {
		return ScrapeOutcome{
			Status:       "failed",
			Confidence:   fused.Confidence,
			ErrorCode:    "NO_MATCH",
			ErrorMessage: fmt.Sprintf("最高匹配置信度仅 %d%%，已拦截防止误覆盖；可从候选中手动选用或贴链接定向抓取", fused.Confidence),
			RawLog:       collectRawLogs(traces),
			Traces:       traces,
			Candidates:   deduped,
		}
	}

	if reviewReason != "" || fused.Confidence < thresh {
		if reviewReason == "" {
			reviewReason = fmt.Sprintf("匹配置信度 %d%% 低于自动暂存阈值 (%d%%)，建议人工核对版本后再加入暂存。", fused.Confidence, thresh)
		}
		return ScrapeOutcome{
			Status:       "review",
			Confidence:   fused.Confidence,
			ErrorCode:    "AMBIGUOUS",
			ReviewReason: reviewReason,
			RawLog:       collectRawLogs(traces),
			Traces:       traces,
			Candidates:   deduped,
			Best:         &fused,
			CoverBytes:   coverBytes,
			CoverInfo:    coverInfo,
		}
	}

	return ScrapeOutcome{
		Status:     "staged",
		Confidence: fused.Confidence,
		Traces:     traces,
		Candidates: deduped,
		Best:       &fused,
		CoverBytes: coverBytes,
		CoverInfo:  coverInfo,
	}
}

func (e *Engine) FetchByURL(ctx context.Context, rawURL string, track model.Track, settings model.AppSettings) ScrapeOutcome {
	e.ApplySettings(settings)
	e.mu.RLock()
	sourcesMap := e.sources
	netease := e.netease
	kugou := e.kugou
	migu := e.migu
	lrclib := e.lrclib
	e.mu.RUnlock()

	rawURL = strings.TrimSpace(rawURL)
	var matched Source
	for _, src := range sourcesMap {
		if src.SupportsURL(rawURL) {
			matched = src
			break
		}
	}
	if matched == nil {
		return ScrapeOutcome{
			Status:       "failed",
			ErrorCode:    "UNSUPPORTED_URL",
			ErrorMessage: "暂不支持该链接格式。支持：网易云音乐 (music.163.com 单曲/专辑)、QQ音乐 (y.qq.com)、Apple Music (music.apple.com)、Deezer (deezer.com)、MusicBrainz (musicbrainz.org/release)",
			Traces: []model.SourceTrace{{
				Source:    "URL 解析器",
				OK:        false,
				ErrorCode: "UNSUPPORTED_URL",
				Detail:    "未匹配到支持的音乐平台链接",
			}},
		}
	}

	cands, tr := matched.FetchByURL(ctx, rawURL, track)
	traces := []model.SourceTrace{tr}
	if len(cands) == 0 {
		return ScrapeOutcome{
			Status:       "failed",
			ErrorCode:    tr.ErrorCode,
			ErrorMessage: tr.Detail,
			RawLog:       tr.RawLog,
			Traces:       traces,
		}
	}
	if settings.AutoSimplified {
		for i := range cands {
			NormalizeCandidateSimplified(&cands[i])
		}
	}

	best := cands[0]
	q := ParseQueryFromTrack(track)

	// Also fetch lyrics for URL-fetched track
	if netease != nil {
		lCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
		lrc, lTrace := netease.FetchLyrics(lCtx, q, &best, settings.WriteLrcTrans)
		cancel()
		traces = append(traces, lTrace)
		if lrc != "" {
			best.Tags.Lyrics = lrc
		}
	}
	if best.Tags.Lyrics == "" && kugou != nil {
		lCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
		lrc, lTrace := kugou.FetchLyrics(lCtx, q, &best, false)
		cancel()
		traces = append(traces, lTrace)
		if lrc != "" {
			best.Tags.Lyrics = lrc
		}
	}
	if best.Tags.Lyrics == "" && migu != nil {
		lCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
		lrc, lTrace := migu.FetchLyrics(lCtx, q, &best, false)
		cancel()
		traces = append(traces, lTrace)
		if lrc != "" {
			best.Tags.Lyrics = lrc
		}
	}
	if best.Tags.Lyrics == "" && lrclib != nil {
		lCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
		lrc, lTrace := lrclib.FetchLyrics(lCtx, q, &best, false)
		cancel()
		traces = append(traces, lTrace)
		if lrc != "" {
			best.Tags.Lyrics = lrc
		}
	}
	if best.Tags.Lyrics != "" && settings.AutoSimplified {
		best.Tags.Lyrics = ConvertLyricsToSimplified(best.Tags.Lyrics)
	}

	var coverBytes []byte
	var coverInfo string
	if best.CoverURL != "" {
		cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		imgBytes, info, cTrace := e.DownloadCover(cCtx, best.CoverURL, settings.MinCoverSize)
		cancel()
		traces = append(traces, cTrace)
		if len(imgBytes) > 0 {
			coverBytes = imgBytes
			coverInfo = info
			best.Tags.CoverInfo = info
		}
	}
	cands[0] = best

	// If single track URL -> direct stage; if album URL with multiple tracks and confidence < 85 -> review so user can pick exact track
	if len(cands) > 1 && best.Confidence < 85 {
		return ScrapeOutcome{
			Status:       "review",
			Confidence:   best.Confidence,
			ErrorCode:    "AMBIGUOUS",
			ReviewReason: fmt.Sprintf("已抓取整张专辑（共 %d 首），请确认对应曲目后点击加入暂存。", len(cands)),
			Traces:       traces,
			Candidates:   cands[:minInt(len(cands), 12)],
			Best:         &best,
			CoverBytes:   coverBytes,
			CoverInfo:    coverInfo,
		}
	}

	return ScrapeOutcome{
		Status:     "staged",
		Confidence: maxInt(best.Confidence, 95),
		Traces:     traces,
		Candidates: cands[:minInt(len(cands), 8)],
		Best:       &best,
		CoverBytes: coverBytes,
		CoverInfo:  coverInfo,
	}
}

func (e *Engine) DownloadCover(ctx context.Context, coverURL string, minSize int) ([]byte, string, model.SourceTrace) {
	start := time.Now()
	trace := model.SourceTrace{Source: "封面下载校验"}
	if strings.TrimSpace(coverURL) == "" {
		return nil, "", trace
	}
	e.mu.RLock()
	client := e.httpClient
	e.mu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, coverURL, nil)
	if err != nil {
		trace.ErrorCode = "NETWORK_ERROR"
		trace.Detail = err.Error()
		return nil, "", trace
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := client.Do(req)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		code, msg := ClassifyHTTPError(0, err)
		trace.ErrorCode = code
		trace.Detail = msg
		return nil, "", trace
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(resp.StatusCode, nil)
		trace.ErrorCode = code
		trace.Detail = fmt.Sprintf("封面下载失败 (HTTP %d): %s", resp.StatusCode, msg)
		return nil, "", trace
	}
	imgBytes, err := io.ReadAll(io.LimitReader(resp.Body, 12<<20))
	if err != nil || len(imgBytes) < 1024 {
		trace.ErrorCode = "PARSE_ERROR"
		trace.Detail = "封面内容无效或过小"
		return nil, "", trace
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(imgBytes))
	if err != nil {
		// Accept WebP / non-stdlib image payloads if Content-Type is image/* instead of discarding valid covers
		ct := http.DetectContentType(imgBytes)
		isWebP := len(imgBytes) >= 12 && string(imgBytes[:4]) == "RIFF" && string(imgBytes[8:12]) == "WEBP"
		if !strings.HasPrefix(ct, "image/") && !isWebP {
			trace.ErrorCode = "PARSE_ERROR"
			trace.Detail = "无法解析封面图像格式"
			return nil, "", trace
		}
		fmtName := strings.ToUpper(strings.TrimPrefix(ct, "image/"))
		if isWebP {
			fmtName = "WEBP"
		}
		info := fmt.Sprintf("%s (%.0f KB)", fmtName, float64(len(imgBytes))/1024.0)
		trace.OK = true
		trace.Detail = fmt.Sprintf("已获取封面 %s", info)
		return imgBytes, info, trace
	}
	info := fmt.Sprintf("%d×%d %s (%.0f KB)", cfg.Width, cfg.Height, strings.ToUpper(format), float64(len(imgBytes))/1024.0)
	trace.OK = true
	if minSize > 0 && (cfg.Width < minSize || cfg.Height < minSize) {
		trace.Warn = true
		trace.Detail = fmt.Sprintf("已获取封面 %s（低于设定的 %dpx 阈值）", info, minSize)
	} else {
		trace.Detail = fmt.Sprintf("已获取高清封面 %s", info)
	}
	return imgBytes, info, trace
}

func scoreCandidate(q Query, c model.Candidate) int {
	titleSim := TextSimilarity(q.Title, c.Tags.Title)
	score := titleSim * 58.0

	if q.Artist != "" {
		artistSim := TextSimilarity(q.Artist, c.Tags.Artist)
		score += artistSim * 27.0
	} else {
		// No artist in original tags -> weight title & duration higher
		score += titleSim * 22.0
	}

	// Duration comparison (hugely important for Studio vs Live / Remix!)
	if q.DurationMs > 0 && c.DurationMs > 0 {
		diffSec := math.Abs(float64(q.DurationMs-c.DurationMs)) / 1000.0
		switch {
		case diffSec <= 2.5:
			score += 15.0
		case diffSec <= 5.0:
			score += 10.0
		case diffSec <= 10.0:
			score += 2.0
		case diffSec <= 20.0:
			score -= 10.0
		default:
			score -= 22.0
		}
	} else {
		score += 5.0
	}

	// Album bonus if existing album matches
	if q.Album != "" && c.Tags.Album != "" {
		albSim := TextSimilarity(q.Album, c.Tags.Album)
		if albSim > 0.7 {
			score += 6.0
		}
	}

	// Penalize Live / Remix / Instrumental mismatch
	candCombined := c.Tags.Title + " " + c.Tags.Album
	candLive := reLiveHint.MatchString(candCombined)
	candRemix := reRemixHint.MatchString(candCombined)
	candInst := reInstHint.MatchString(candCombined)

	if q.IsLive != candLive {
		score -= 18.0
	}
	if q.IsRemix != candRemix {
		score -= 15.0
	}
	if q.IsInst != candInst {
		score -= 20.0
	}

	// Penalize obvious compilation/DJ albums if not asked for
	lowAlb := strings.ToLower(c.Tags.Album)
	if strings.Contains(lowAlb, "抖音") || strings.Contains(lowAlb, "热门精选") || strings.Contains(lowAlb, "网红") {
		score -= 20.0
	}

	res := int(math.Round(score))
	if res < 0 {
		res = 0
	}
	if res > 99 {
		res = 99
	}
	return res
}

func buildMatchNotes(q Query, c model.Candidate) string {
	var notes []string
	if q.DurationMs > 0 && c.DurationMs > 0 {
		diffSec := int(math.Round(math.Abs(float64(q.DurationMs-c.DurationMs)) / 1000.0))
		if diffSec <= 2 {
			notes = append(notes, "时长吻合")
		} else {
			notes = append(notes, fmt.Sprintf("时长差 %ds", diffSec))
		}
	}
	if c.Tags.Year != "" {
		notes = append(notes, c.Tags.Year)
	}
	if c.CoverURL != "" {
		notes = append(notes, "含封面")
	}
	return strings.Join(notes, " · ")
}

func detectConflictReason(q Query, best model.Candidate, cands []model.Candidate) string {
	candCombined := best.Tags.Title + " " + best.Tags.Album
	candLive := reLiveHint.MatchString(candCombined)
	if q.IsLive && !candLive {
		return "文件名/原标签包含 Live/现场 特征，但最佳候选为录音室版，已挂起等待人工确认版本。"
	}
	if !q.IsLive && candLive {
		return "最佳候选疑似现场版 (Live)，与原文件特征不一致，请人工核对。"
	}
	if q.DurationMs > 0 && best.DurationMs > 0 {
		diffSec := int(math.Round(math.Abs(float64(q.DurationMs-best.DurationMs)) / 1000.0))
		if diffSec > 8 {
			return fmt.Sprintf("音频实际时长与最佳候选相差 %d 秒（可能为不同发行版/Live版），建议核对后手动选择。", diffSec)
		}
	}
	if len(cands) >= 2 && cands[0].Confidence-cands[1].Confidence <= 3 &&
		NormalizeForMatch(cands[0].Tags.Album) != NormalizeForMatch(cands[1].Tags.Album) &&
		cands[0].Confidence < 92 {
		return fmt.Sprintf("检测到多个高分发行版候选（《%s》 vs 《%s》），请确认目标专辑。", cands[0].Tags.Album, cands[1].Tags.Album)
	}
	return ""
}

func fuseFields(best model.Candidate, all []model.Candidate) model.Candidate {
	fused := best
	usedSources := []string{best.Source}
	addSrc := func(s string) {
		for _, u := range usedSources {
			if u == s {
				return
			}
		}
		usedSources = append(usedSources, s)
	}

	// Look for high-res Apple Music cover or missing year/genre/trackNumber among matching candidates
	for _, c := range all {
		if c.Confidence < best.Confidence-10 {
			continue
		}
		if TextSimilarity(best.Tags.Title, c.Tags.Title) < 0.75 {
			continue
		}
		// Prefer Apple Music 1200x1200, Kugou 1080x1080, or Deezer 1000x1000 HD covers
		if c.Source == "Apple Music" && c.CoverURL != "" && best.Source != "Apple Music" {
			fused.CoverURL = c.CoverURL
			fused.Tags.CoverURL = c.CoverURL
			addSrc("Apple封面")
		} else if (c.Source == "酷狗音乐" || c.Source == "Deezer") && c.CoverURL != "" && fused.CoverURL == "" {
			fused.CoverURL = c.CoverURL
			fused.Tags.CoverURL = c.CoverURL
			addSrc(c.Source)
		} else if fused.CoverURL == "" && c.CoverURL != "" {
			fused.CoverURL = c.CoverURL
			fused.Tags.CoverURL = c.CoverURL
			addSrc(c.Source)
		}
		if fused.Tags.Year == "" && c.Tags.Year != "" {
			fused.Tags.Year = c.Tags.Year
			addSrc(c.Source)
		}
		if fused.Tags.Genre == "" && c.Tags.Genre != "" {
			fused.Tags.Genre = c.Tags.Genre
		}
		if fused.Tags.TrackNumber == "" && c.Tags.TrackNumber != "" {
			fused.Tags.TrackNumber = c.Tags.TrackNumber
		}
		if fused.Tags.DiscNumber == "" && c.Tags.DiscNumber != "" {
			fused.Tags.DiscNumber = c.Tags.DiscNumber
		}
		if fused.Tags.AlbumArtist == "" && c.Tags.AlbumArtist != "" {
			fused.Tags.AlbumArtist = c.Tags.AlbumArtist
		}
	}

	fused.Source = strings.Join(usedSources, " + ")
	return fused
}

func deduplicateCandidates(cands []model.Candidate, max int) []model.Candidate {
	seen := make(map[string]bool)
	out := make([]model.Candidate, 0, max)
	for _, c := range cands {
		key := NormalizeForMatch(c.Tags.Title) + "|" + NormalizeForMatch(c.Tags.Artist) + "|" + NormalizeForMatch(c.Tags.Album)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
		if len(out) >= max {
			break
		}
	}
	return out
}

func hasUltraMatch(cands []model.Candidate) bool {
	for _, c := range cands {
		if c.Confidence >= 94 {
			return true
		}
	}
	return false
}

func hasHighResCover(cands []model.Candidate) bool {
	for _, c := range cands {
		if (c.Source == "Apple Music" || c.Source == "酷狗音乐" || c.Source == "Deezer") && c.CoverURL != "" && c.Confidence >= 85 {
			return true
		}
	}
	return false
}

func completenessScore(c model.Candidate) int {
	sc := 0
	if c.CoverURL != "" {
		sc += 2
	}
	if c.Tags.Year != "" {
		sc += 1
	}
	if c.Tags.TrackNumber != "" {
		sc += 1
	}
	if c.Source == "Apple Music" {
		sc += 1
	}
	return sc
}

func collectRawLogs(traces []model.SourceTrace) string {
	var lines []string
	for _, tr := range traces {
		if tr.RawLog != "" {
			lines = append(lines, fmt.Sprintf("[%s] %s", tr.Source, tr.RawLog))
		}
	}
	return strings.Join(lines, "\n")
}
