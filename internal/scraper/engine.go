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
	"github.com/tagflow/music-tag/internal/tagger"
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
	breaker     *sourceBreaker
	covers      *coverCache
	proxyURL    string
}

func NewEngine(proxyURL string) *Engine {
	e := &Engine{
		breaker: newSourceBreaker(3, 2*time.Minute),
		covers:  newCoverCache(256, 64<<20, 30*time.Minute),
	}
	e.Configure(proxyURL)
	return e
}

func (e *Engine) Configure(proxyURL string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.breaker == nil {
		e.breaker = newSourceBreaker(3, 2*time.Minute)
	}
	if e.covers == nil {
		e.covers = newCoverCache(256, 64<<20, 30*time.Minute)
	}
	if e.httpClient != nil && e.proxyURL == proxyURL {
		return
	}
	// Reset circuit breakers when proxy configuration changes so previously unreachable sources recover immediately
	e.breaker.Reset()
	client := NewHTTPClient(proxyURL, 9*time.Second)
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

type lyricsProvider struct {
	key        string
	label      string
	src        LyricsSource
	mergeTrans bool
}

func (e *Engine) enabledLyricsProviders(settings model.AppSettings) []lyricsProvider {
	e.mu.RLock()
	netease := e.netease
	kugou := e.kugou
	migu := e.migu
	lrclib := e.lrclib
	e.mu.RUnlock()

	catalog := map[string]lyricsProvider{
		"netease": {key: "netease", label: "网易云歌词", src: netease, mergeTrans: settings.WriteLrcTrans},
		"kugou":   {key: "kugou", label: "酷狗歌词", src: kugou},
		"migu":    {key: "migu", label: "咪咕歌词", src: migu},
		"lrclib":  {key: "lrclib", label: "LRCLIB 歌词", src: lrclib},
	}

	var out []lyricsProvider
	seen := make(map[string]bool)
	for _, k := range settings.SourcesOrder {
		if p, ok := catalog[k]; ok && p.src != nil && !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		for _, k := range []string{"netease", "kugou", "migu", "lrclib"} {
			if p, ok := catalog[k]; ok && p.src != nil {
				out = append(out, p)
			}
		}
	}
	return out
}

// fetchLyricsFast races enabled lyrics sources in parallel tiers (2 per tier),
// skips circuit-broken sources, prefers bilingual Netease lyrics briefly when WriteLrcTrans is enabled,
// and cancels slower sibling calls as soon as a valid lyric is found.
func (e *Engine) fetchLyricsFast(ctx context.Context, q Query, chosen *model.Candidate, settings model.AppSettings, perSourceTimeout time.Duration) (string, string, []model.SourceTrace) {
	providers := e.enabledLyricsProviders(settings)
	var allTraces []model.SourceTrace

	for start := 0; start < len(providers); start += 2 {
		if ctx.Err() != nil {
			break
		}
		end := minInt(start+2, len(providers))
		batch := providers[start:end]

		var active []lyricsProvider
		for _, p := range batch {
			if ok, rem, lastErr := e.breaker.Allow(p.key); !ok {
				allTraces = append(allTraces, model.SourceTrace{
					Source:    p.label,
					OK:        false,
					ErrorCode: lastErr,
					Detail:    fmt.Sprintf("已临时熔断冷却中（剩余 %ds，跳过等待）", maxInt(1, int(rem.Seconds()))),
				})
				continue
			}
			active = append(active, p)
		}
		if len(active) == 0 {
			continue
		}

		type lrcRes struct {
			idx   int
			p     lyricsProvider
			lrc   string
			trace model.SourceTrace
		}

		tierCtx, tierCancel := context.WithTimeout(ctx, perSourceTimeout)
		resCh := make(chan lrcRes, len(active))
		for i, p := range active {
			i, p := i, p
			go func() {
				lrc, tr := p.src.FetchLyrics(tierCtx, q, chosen, p.mergeTrans)
				resCh <- lrcRes{idx: i, p: p, lrc: strings.TrimSpace(lrc), trace: tr}
			}()
		}

		results := make([]*lrcRes, len(active))
		received := 0
		var picked *lrcRes
		var graceTimer *time.Timer
		var graceCh <-chan time.Time

		for received < len(active) {
			select {
			case r := <-resCh:
				received++
				rCopy := r
				results[r.idx] = &rCopy
				if r.lrc != "" {
					if r.idx == 0 {
						// Primary source in this tier hit -> take immediately and cancel sibling
						picked = &rCopy
						tierCancel()
					} else if picked == nil {
						picked = &rCopy
						// If primary is Netease with bilingual lyrics enabled, grant a brief 450ms grace window
						if active[0].key == "netease" && settings.WriteLrcTrans && results[0] == nil {
							graceTimer = time.NewTimer(450 * time.Millisecond)
							graceCh = graceTimer.C
						} else {
							tierCancel()
						}
					}
				}
			case <-graceCh:
				tierCancel()
				graceCh = nil
			}
			if picked != nil && (graceCh == nil || received == len(active)) {
				break
			}
		}
		if graceTimer != nil {
			graceTimer.Stop()
		}
		tierCancel()

		// Record breaker stats & traces for completed calls in deterministic order
		for _, r := range results {
			if r == nil {
				continue
			}
			if r.trace.OK || !isBreakerErrorCode(r.trace.ErrorCode) {
				e.breaker.RecordSuccess(r.p.key)
			} else if ctx.Err() == nil && picked == nil {
				// Only penalize breaker if the call genuinely failed rather than being cancelled by sibling win
				e.breaker.RecordFailure(r.p.key, r.p.label, r.trace.ErrorCode)
			}
			allTraces = append(allTraces, r.trace)
		}

		if picked != nil {
			lyrics := picked.lrc
			if settings.AutoSimplified {
				lyrics = ConvertLyricsToSimplified(lyrics)
			}
			return lyrics, picked.p.label, allTraces
		}
	}

	return "", "", allTraces
}

// FetchLyricsForCandidate enriches a chosen candidate with synchronized lyrics if missing.
func (e *Engine) FetchLyricsForCandidate(ctx context.Context, track model.Track, cand *model.Candidate, settings model.AppSettings) (string, []model.SourceTrace) {
	e.ApplySettings(settings)
	q := ParseQueryFromTrack(track)
	lrc, _, traces := e.fetchLyricsFast(ctx, q, cand, settings, 8*time.Second)
	return lrc, traces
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

	// Fast surgical path: when user explicitly chose ONLY "lyrics", race lyrics sources directly
	// without hitting Apple Music / MusicBrainz / QQ Music or downloading covers.
	if isLyricsOnlyFields(fieldSet) {
		emit("并发检索同步 LRC 歌词")
		lyricsTimeout := time.Duration(8+settings.ScrapeMaxRetries*3) * time.Second
		if lyricsTimeout > 18*time.Second {
			lyricsTimeout = 18 * time.Second
		}
		lyrics, lrcSource, lTraces := e.fetchLyricsFast(ctx, q, nil, settings, lyricsTimeout)
		traces = append(traces, lTraces...)
		if strings.TrimSpace(lyrics) == "" {
			return ScrapeOutcome{
				Status:       "failed",
				ErrorCode:    "NO_MATCH",
				ErrorMessage: "未从已启用歌词源找到匹配歌词",
				RawLog:       collectRawLogs(traces),
				Traces:       traces,
				Candidates:   []model.Candidate{},
			}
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

	// Snappy per-source timeout leaves room for backoff retries without stalling the queue
	perSourceTimeout := time.Duration(8+settings.ScrapeMaxRetries*4) * time.Second
	if perSourceTimeout > 20*time.Second {
		perSourceTimeout = 20 * time.Second
	}

	var fq Query
	runFilenameCue := false
	if isMismatch {
		fq = BuildFilenameCueQuery(track)
		if NormalizeForMatch(fq.Title) != "" && NormalizeForMatch(fq.Title) != NormalizeForMatch(q.Title) {
			runFilenameCue = true
		}
	}
	wantCover := wantField(fieldSet, "cover")

	// Query metadata sources in parallel tiers (3 sources per tier) for 3-5x speedup while
	// still stopping early once Tier 1 produces a strong match + usable cover.
	const tierSize = 3
	for tierStart := 0; tierStart < len(metaSources); tierStart += tierSize {
		if ctx.Err() != nil {
			break
		}
		tierEnd := minInt(tierStart+tierSize, len(metaSources))
		tier := metaSources[tierStart:tierEnd]

		tierNames := make([]string, 0, len(tier))
		for _, src := range tier {
			tierNames = append(tierNames, src.DisplayName())
		}
		emit("并发检索 " + strings.Join(tierNames, " / "))

		type srcResult struct {
			src     Source
			skipped bool
			cands   []model.Candidate
			tr      model.SourceTrace
			fCands  []model.Candidate
			fTr     *model.SourceTrace
		}
		results := make([]srcResult, len(tier))
		var wg sync.WaitGroup

		for idx, src := range tier {
			idx, src := idx, src
			if ok, rem, lastErr := e.breaker.Allow(src.Name()); !ok {
				results[idx] = srcResult{
					src:     src,
					skipped: true,
					tr: model.SourceTrace{
						Source:    src.DisplayName(),
						OK:        false,
						ErrorCode: lastErr,
						Detail:    fmt.Sprintf("已临时熔断冷却中（剩余 %ds，跳过等待）", maxInt(1, int(rem.Seconds()))),
					},
				}
				continue
			}

			wg.Add(1)
			go func() {
				defer wg.Done()
				var subWG sync.WaitGroup
				var cands []model.Candidate
				var tr model.SourceTrace
				var fCands []model.Candidate
				var fTr model.SourceTrace
				hasF := false

				subWG.Add(1)
				go func() {
					defer subWG.Done()
					sCtx, cancel := context.WithTimeout(ctx, perSourceTimeout)
					cands, tr = src.Search(sCtx, q)
					cancel()
				}()

				if runFilenameCue && ctx.Err() == nil {
					hasF = true
					subWG.Add(1)
					go func() {
						defer subWG.Done()
						fCtx, fCancel := context.WithTimeout(ctx, minDuration(perSourceTimeout, 8*time.Second))
						fCands, fTr = src.Search(fCtx, fq)
						fCancel()
						fTr.Source = src.DisplayName() + " (文件名线索)"
					}()
				}

				subWG.Wait()
				res := srcResult{src: src, cands: cands, tr: tr, fCands: fCands}
				if hasF {
					res.fTr = &fTr
				}
				results[idx] = res
			}()
		}

		wg.Wait()

		for _, res := range results {
			traces = append(traces, res.tr)
			if !res.skipped {
				if res.tr.OK || !isBreakerErrorCode(res.tr.ErrorCode) {
					e.breaker.RecordSuccess(res.src.Name())
				} else if ctx.Err() == nil {
					e.breaker.RecordFailure(res.src.Name(), res.src.DisplayName(), res.tr.ErrorCode)
				}
			}

			switch res.tr.ErrorCode {
			case "RATE_LIMIT":
				rateLimitCount++
			case "TIMEOUT":
				timeoutCount++
			case "NETWORK_ERROR":
				networkErrCount++
			}

			for i := range res.cands {
				if settings.AutoSimplified {
					NormalizeCandidateSimplified(&res.cands[i])
				}
				normalizeCandidateArtists(&res.cands[i], settings.ArtistSeparator)
				res.cands[i].Confidence = scoreCandidate(q, res.cands[i])
				res.cands[i].MatchNotes = buildMatchNotes(q, res.cands[i])
				if isMismatch {
					res.cands[i].MatchNotes = "标签线索 · " + res.cands[i].MatchNotes
				}
				allCands = append(allCands, res.cands[i])
			}

			if res.fTr != nil {
				traces = append(traces, *res.fTr)
				for i := range res.fCands {
					if settings.AutoSimplified {
						NormalizeCandidateSimplified(&res.fCands[i])
					}
					normalizeCandidateArtists(&res.fCands[i], settings.ArtistSeparator)
					res.fCands[i].Confidence = scoreCandidate(fq, res.fCands[i])
					res.fCands[i].MatchNotes = "文件名线索 · " + buildMatchNotes(fq, res.fCands[i])
					allCands = append(allCands, res.fCands[i])
				}
			}
		}

		emit("已完成 " + strings.Join(tierNames, " / "))

		// Fast path: if not conflicting and we already have a strong match (+ usable cover when requested), stop early!
		if !isMismatch && hasUltraMatch(allCands) && (!wantCover || hasHighResCover(allCands)) {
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

	// Fetch lyrics and download cover art IN PARALLEL since they are completely independent
	var (
		lyrics     string
		lrcTraces  []model.SourceTrace
		coverBytes []byte
		coverInfo  string
		coverTrace *model.SourceTrace
		enrichWG   sync.WaitGroup
	)
	needLyrics := wantField(fieldSet, "lyrics")
	needCover := wantField(fieldSet, "cover") && fused.CoverURL != ""
	if needLyrics && needCover {
		emit("并发拉取同步歌词与高清封面")
	} else if needLyrics {
		emit("并发拉取同步 LRC 歌词")
	} else if needCover {
		emit("下载并校验封面画质")
	}

	if needLyrics {
		enrichWG.Add(1)
		go func() {
			defer enrichWG.Done()
			lyricsTimeout := time.Duration(8+settings.ScrapeMaxRetries*3) * time.Second
			if lyricsTimeout > 16*time.Second {
				lyricsTimeout = 16 * time.Second
			}
			lrc, _, lTr := e.fetchLyricsFast(ctx, q, &fused, settings, lyricsTimeout)
			lyrics = lrc
			lrcTraces = lTr
		}()
	}

	if needCover {
		enrichWG.Add(1)
		go func() {
			defer enrichWG.Done()
			cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			imgBytes, info, cTr := e.DownloadCover(cCtx, fused.CoverURL, settings.MinCoverSize)
			cancel()
			coverBytes = imgBytes
			coverInfo = info
			coverTrace = &cTr
		}()
	}

	enrichWG.Wait()

	if len(lrcTraces) > 0 {
		traces = append(traces, lrcTraces...)
	}
	if lyrics != "" {
		fused.Tags.Lyrics = lyrics
		deduped[0].Tags.Lyrics = lyrics
	}
	if coverTrace != nil {
		traces = append(traces, *coverTrace)
	}
	if len(coverBytes) > 0 {
		fused.Tags.CoverInfo = coverInfo
		deduped[0].Tags.CoverInfo = coverInfo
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
	for i := range cands {
		if settings.AutoSimplified {
			NormalizeCandidateSimplified(&cands[i])
		}
		normalizeCandidateArtists(&cands[i], settings.ArtistSeparator)
	}

	best := cands[0]
	q := ParseQueryFromTrack(track)

	// Fetch lyrics & cover in parallel for URL-fetched track
	var (
		lrcTraces  []model.SourceTrace
		coverBytes []byte
		coverInfo  string
		coverTrace *model.SourceTrace
		urlWG      sync.WaitGroup
	)
	urlWG.Add(1)
	go func() {
		defer urlWG.Done()
		lrc, _, lTr := e.fetchLyricsFast(ctx, q, &best, settings, 7*time.Second)
		lrcTraces = lTr
		if lrc != "" {
			best.Tags.Lyrics = lrc
		}
	}()
	if best.CoverURL != "" {
		urlWG.Add(1)
		go func() {
			defer urlWG.Done()
			cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			imgBytes, info, cTr := e.DownloadCover(cCtx, best.CoverURL, settings.MinCoverSize)
			cancel()
			coverBytes = imgBytes
			coverInfo = info
			coverTrace = &cTr
		}()
	}
	urlWG.Wait()
	traces = append(traces, lrcTraces...)
	if coverTrace != nil {
		traces = append(traces, *coverTrace)
	}
	if len(coverBytes) > 0 {
		best.Tags.CoverInfo = coverInfo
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
	coverURL = strings.TrimSpace(coverURL)
	if coverURL == "" {
		return nil, "", trace
	}

	buildFromCache := func(entry *coverCacheEntry, prefix string) ([]byte, string, model.SourceTrace) {
		info := formatCachedCoverInfo(entry)
		trace.ElapsedMs = time.Since(start).Milliseconds()
		trace.OK = true
		if minSize > 0 && entry.width > 0 && entry.height > 0 && (entry.width < minSize || entry.height < minSize) {
			trace.Warn = true
			trace.Detail = fmt.Sprintf("%s %s（低于设定的 %dpx 阈值）", prefix, info, minSize)
		} else {
			trace.Detail = fmt.Sprintf("%s %s", prefix, info)
		}
		return entry.data, info, trace
	}

	// Fast memory cache + singleflight deduplication (same album cover downloaded only once!)
	var flight *coverFlight
	if e.covers != nil {
		entry, fl, isLeader := e.covers.AcquireFlight(coverURL)
		if entry != nil {
			return buildFromCache(entry, "命中封面内存缓存 ·")
		}
		if !isLeader && fl != nil {
			select {
			case <-fl.done:
				if fl.entry != nil {
					return buildFromCache(fl.entry, "复用同专辑封面 ·")
				}
				trace.ElapsedMs = time.Since(start).Milliseconds()
				trace.ErrorCode = fl.code
				trace.Detail = fl.err
				return nil, "", trace
			case <-ctx.Done():
				trace.ElapsedMs = time.Since(start).Milliseconds()
				trace.ErrorCode = "TIMEOUT"
				trace.Detail = "等待封面下载超时"
				return nil, "", trace
			}
		}
		flight = fl
	}

	finishFail := func(code, msg string) ([]byte, string, model.SourceTrace) {
		trace.ElapsedMs = time.Since(start).Milliseconds()
		trace.ErrorCode = code
		trace.Detail = msg
		if e.covers != nil && flight != nil {
			e.covers.FinishFlight(coverURL, flight, nil, code, msg)
		}
		return nil, "", trace
	}

	e.mu.RLock()
	client := e.httpClient
	e.mu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, coverURL, nil)
	if err != nil {
		return finishFail("NETWORK_ERROR", err.Error())
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := client.Do(req)
	trace.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		code, msg := ClassifyHTTPError(0, err)
		return finishFail(code, msg)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		code, msg := ClassifyHTTPError(resp.StatusCode, nil)
		return finishFail(code, fmt.Sprintf("封面下载失败 (HTTP %d): %s", resp.StatusCode, msg))
	}
	imgBytes, err := io.ReadAll(io.LimitReader(resp.Body, 12<<20))
	if err != nil || len(imgBytes) < 1024 {
		return finishFail("PARSE_ERROR", "封面内容无效或过小")
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(imgBytes))
	if err != nil {
		// Accept WebP / non-stdlib image payloads if Content-Type is image/* instead of discarding valid covers
		ct := http.DetectContentType(imgBytes)
		isWebP := len(imgBytes) >= 12 && string(imgBytes[:4]) == "RIFF" && string(imgBytes[8:12]) == "WEBP"
		if !strings.HasPrefix(ct, "image/") && !isWebP {
			return finishFail("PARSE_ERROR", "无法解析封面图像格式")
		}
		fmtName := strings.ToUpper(strings.TrimPrefix(ct, "image/"))
		if isWebP {
			fmtName = "WEBP"
		}
		info := fmt.Sprintf("%s (%.0f KB)", fmtName, float64(len(imgBytes))/1024.0)
		entry := &coverCacheEntry{data: imgBytes, format: fmtName, info: info}
		if e.covers != nil && flight != nil {
			e.covers.FinishFlight(coverURL, flight, entry, "", "")
		}
		trace.OK = true
		trace.Detail = fmt.Sprintf("已获取封面 %s", info)
		return imgBytes, info, trace
	}
	fmtName := strings.ToUpper(format)
	info := fmt.Sprintf("%d×%d %s (%.0f KB)", cfg.Width, cfg.Height, fmtName, float64(len(imgBytes))/1024.0)
	entry := &coverCacheEntry{data: imgBytes, width: cfg.Width, height: cfg.Height, format: fmtName, info: info}
	if e.covers != nil && flight != nil {
		e.covers.FinishFlight(coverURL, flight, entry, "", "")
	}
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
		if c.Confidence >= 90 {
			return true
		}
	}
	return false
}

func hasHighResCover(cands []model.Candidate) bool {
	for _, c := range cands {
		if c.CoverURL != "" && c.Confidence >= 85 {
			return true
		}
	}
	return false
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func normalizeCandidateArtists(c *model.Candidate, sep string) {
	if c == nil {
		return
	}
	sep = tagger.NormalizeArtistSeparator(sep)
	if norm, _, changed := tagger.NormalizeArtistString(c.Tags.Artist, sep); changed {
		c.Tags.Artist = norm
	}
	if norm, _, changed := tagger.NormalizeArtistString(c.Tags.AlbumArtist, sep); changed {
		c.Tags.AlbumArtist = norm
	}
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
