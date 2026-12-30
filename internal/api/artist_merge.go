package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/tagflow/music-tag/internal/logger"
	"github.com/tagflow/music-tag/internal/model"
	"github.com/tagflow/music-tag/internal/scraper"
	"github.com/tagflow/music-tag/internal/store"
)

type ArtistAliasEntry struct {
	Name       string `json:"name"`
	TrackCount int    `json:"track_count"`
}

type ArtistMergeSuggestion struct {
	ID            string             `json:"id"`
	Canonical     string             `json:"canonical"`
	Aliases       []ArtistAliasEntry `json:"aliases"` // all distinct names in group (including canonical if present)
	TotalTracks   int                `json:"total_tracks"`
	ChangeTracks  int                `json:"change_tracks"` // tracks whose name != canonical
	Reason        string             `json:"reason"`
	Source        string             `json:"source"` // "AI 识别" | "本地规则" | "AI + 规则"
	Confidence    int                `json:"confidence"`
}

var reCollabSep = regexp.MustCompile(`(?i)(\s*[/／|｜]\s*|\s*[&＆]\s*|\s+feat\.?\s+|\s+ft\.?\s+|\s+x\s+|、|,|，|;|；|\s*\+\s*)`)

func isCollaborationArtist(name string) bool {
	return reCollabSep.MatchString(name)
}

func hasCJKRunes(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func extractCJKOnly(s string) string {
	s = scraper.ToSimplified(s)
	var b strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normArtistCompact(s string) string {
	s = strings.ToLower(scraper.ToSimplified(strings.TrimSpace(s)))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// detectArtistAliasesByRules catches deterministic duplicate artist names with zero AI cost:
// 1. Case / whitespace / punctuation / Traditional-Simplified variants ("周杰倫" <-> "周杰伦", "BEYOND" <-> "Beyond")
// 2. Mixed English+Chinese stage-name prefix/suffix ("G.E.M.邓紫棋" <-> "邓紫棋", "周杰伦 (Jay Chou)" <-> "周杰伦")
// Collaborations ("A / B", "A & B", "A feat. B") are strictly excluded from solo artist merging.
func detectArtistAliasesByRules(stats []store.ArtistNameStat) []scraper.AIArtistAliasGroup {
	countMap := make(map[string]int, len(stats))
	for _, st := range stats {
		countMap[st.Name] = st.TrackCount
	}

	// Pass 1: exact normalized compact key (Traditional->Simplified + lowercase + strip spaces/dots)
	byCompact := make(map[string][]string)
	for _, st := range stats {
		if isCollaborationArtist(st.Name) {
			continue
		}
		key := normArtistCompact(st.Name)
		if key == "" {
			continue
		}
		byCompact[key] = append(byCompact[key], st.Name)
	}

	var out []scraper.AIArtistAliasGroup
	for _, names := range byCompact {
		if len(names) < 2 {
			continue
		}
		canon := pickBestCanonical(names, countMap)
		out = append(out, scraper.AIArtistAliasGroup{
			Canonical:  canon,
			Aliases:    names,
			Reason:     "简繁 / 大小写 / 空格标点差异",
			Confidence: 97,
		})
	}

	// Pass 2: CJK core match for mixed Latin+Chinese names like "G.E.M.邓紫棋" vs "邓紫棋", "周杰伦 (Jay Chou)" vs "周杰伦"
	byCJK := make(map[string][]string)
	for _, st := range stats {
		if isCollaborationArtist(st.Name) {
			continue
		}
		cjk := extractCJKOnly(st.Name)
		if len([]rune(cjk)) < 2 {
			continue
		}
		byCJK[cjk] = append(byCJK[cjk], st.Name)
	}
	for cjk, names := range byCJK {
		if len(names) < 2 {
			continue
		}
		// Only group if at least one entry is pure CJK (or shares exact same CJK core with Latin prefix/suffix)
		canon := pickBestCanonical(names, countMap)
		if extractCJKOnly(canon) == cjk {
			// Prefer pure Simplified Chinese name if present
			for _, n := range names {
				if scraper.ToSimplified(strings.TrimSpace(n)) == cjk {
					canon = cjk
					break
				}
			}
		}
		out = append(out, scraper.AIArtistAliasGroup{
			Canonical:  canon,
			Aliases:    names,
			Reason:     fmt.Sprintf("中英文艺名前后缀变体（核心歌手名「%s」）", cjk),
			Confidence: 94,
		})
	}

	return out
}

func pickBestCanonical(names []string, countMap map[string]int) string {
	best := names[0]
	bestScore := -1
	for _, n := range names {
		sc := countMap[n] * 2
		simp := scraper.ToSimplified(n)
		if simp == n {
			sc += 20 // prefer Simplified Chinese
		}
		if hasCJKRunes(n) && extractCJKOnly(n) == simp {
			sc += 15 // prefer clean pure Chinese name without extra brackets/prefixes
		}
		if sc > bestScore || (sc == bestScore && len(n) < len(best)) {
			bestScore = sc
			best = n
		}
	}
	return scraper.ToSimplified(strings.TrimSpace(best))
}

func (s *Server) handleAIDetectArtists(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UseAI *bool `json:"use_ai"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	wantAI := true
	if body.UseAI != nil {
		wantAI = *body.UseAI
	}

	stats, err := s.store.ListAllArtistNamesWithCounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	countMap := make(map[string]int, len(stats))
	aiInputs := make([]scraper.ArtistAliasInput, 0, len(stats))
	for _, st := range stats {
		countMap[st.Name] = st.TrackCount
		aiInputs = append(aiInputs, scraper.ArtistAliasInput{Name: st.Name, TrackCount: st.TrackCount})
	}

	// 1. Always run instant deterministic local rules
	ruleGroups := detectArtistAliasesByRules(stats)

	// 2. Optionally run AI semantic detection (catches Jay Chou <-> 周杰伦, Eason Chan <-> 陈奕迅, Mayday <-> 五月天, etc.)
	settings, _ := s.store.GetSettings()
	aiConfigured := scraper.IsAIConfigured(settings)
	aiUsed := false
	aiError := ""
	var aiGroups []scraper.AIArtistAliasGroup

	if wantAI && aiConfigured && len(aiInputs) >= 2 {
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		res, err := s.engine.DetectArtistAliasesAI(ctx, aiInputs, settings)
		cancel()
		if err != nil {
			aiError = err.Error()
			logger.Module("ai").Warn("AI 歌手去重检测失败，回退至本地规则", "error", err)
		} else {
			aiGroups = res
			aiUsed = true
			logger.Module("ai").Info("AI 歌手去重检测完成", "artists", len(aiInputs), "ai_groups", len(aiGroups), "model", settings.AIModel)
		}
	}

	// 3. Merge ruleGroups + aiGroups via Union-Find so overlapping aliases collapse into single crisp groups
	merged := unifyArtistSuggestions(ruleGroups, aiGroups, countMap)

	writeJSON(w, http.StatusOK, map[string]any{
		"total_artists": len(stats),
		"ai_configured": aiConfigured,
		"ai_used":       aiUsed,
		"ai_model":      settings.AIModel,
		"ai_error":      aiError,
		"groups":        merged,
	})
}

func unifyArtistSuggestions(
	ruleGroups []scraper.AIArtistAliasGroup,
	aiGroups []scraper.AIArtistAliasGroup,
	countMap map[string]int,
) []ArtistMergeSuggestion {
	parent := make(map[string]string)
	var find func(string) string
	find = func(x string) string {
		if _, ok := parent[x]; !ok {
			parent[x] = x
			return x
		}
		if parent[x] != x {
			parent[x] = find(parent[x])
		}
		return parent[x]
	}
	union := func(a, b string) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}

	type metaTag struct {
		canonical  string
		reason     string
		confidence int
		fromAI     bool
		fromRule   bool
	}
	nodeMeta := make(map[string]metaTag)

	ingest := func(groups []scraper.AIArtistAliasGroup, isAI bool) {
		for _, g := range groups {
			if len(g.Aliases) == 0 {
				continue
			}
			first := g.Aliases[0]
			find(first)
			for _, a := range g.Aliases[1:] {
				union(first, a)
			}
			for _, a := range g.Aliases {
				m := nodeMeta[a]
				if isAI {
					m.fromAI = true
					if g.Canonical != "" {
						m.canonical = g.Canonical
					}
					if g.Reason != "" {
						m.reason = g.Reason
					}
					if g.Confidence > m.confidence {
						m.confidence = g.Confidence
					}
				} else {
					m.fromRule = true
					if m.canonical == "" {
						m.canonical = g.Canonical
					}
					if m.reason == "" {
						m.reason = g.Reason
					}
					if g.Confidence > m.confidence {
						m.confidence = g.Confidence
					}
				}
				nodeMeta[a] = m
			}
		}
	}

	ingest(ruleGroups, false)
	ingest(aiGroups, true)

	clusters := make(map[string][]string)
	for name := range parent {
		root := find(name)
		clusters[root] = append(clusters[root], name)
	}

	out := make([]ArtistMergeSuggestion, 0, len(clusters))
	idx := 0
	for _, members := range clusters {
		if len(members) < 2 {
			// Single entry only makes sense if its canonical differs (e.g. Traditional -> Simplified)
			if len(members) == 1 {
				m := nodeMeta[members[0]]
				if m.canonical == "" || m.canonical == members[0] {
					continue
				}
			} else {
				continue
			}
		}

		// Determine canonical, reason, source, confidence across cluster
		var canon, reason string
		conf := 0
		hasAI, hasRule := false, false
		for _, nm := range members {
			m := nodeMeta[nm]
			if m.fromAI {
				hasAI = true
				if m.canonical != "" {
					canon = m.canonical
				}
				if m.reason != "" {
					reason = m.reason
				}
			}
			if m.fromRule {
				hasRule = true
			}
			if m.confidence > conf {
				conf = m.confidence
			}
		}
		if canon == "" {
			canon = pickBestCanonical(members, countMap)
		}
		if reason == "" {
			for _, nm := range members {
				if nodeMeta[nm].reason != "" {
					reason = nodeMeta[nm].reason
					break
				}
			}
		}

		srcLabel := "本地规则"
		if hasAI && hasRule {
			srcLabel = "AI + 规则"
		} else if hasAI {
			srcLabel = "AI 识别"
		}

		// Sort members: canonical first, then track count desc
		sort.Slice(members, func(i, j int) bool {
			if members[i] == canon && members[j] != canon {
				return true
			}
			if members[j] == canon && members[i] != canon {
				return false
			}
			if countMap[members[i]] != countMap[members[j]] {
				return countMap[members[i]] > countMap[members[j]]
			}
			return members[i] < members[j]
		})

		entries := make([]ArtistAliasEntry, 0, len(members))
		totalTracks := 0
		changeTracks := 0
		for _, nm := range members {
			cnt := countMap[nm]
			entries = append(entries, ArtistAliasEntry{Name: nm, TrackCount: cnt})
			totalTracks += cnt
			if nm != canon {
				changeTracks += cnt
			}
		}
		if changeTracks == 0 {
			continue
		}

		idx++
		out = append(out, ArtistMergeSuggestion{
			ID:           fmt.Sprintf("artist-merge-%d", idx),
			Canonical:    canon,
			Aliases:      entries,
			TotalTracks:  totalTracks,
			ChangeTracks: changeTracks,
			Reason:       reason,
			Source:       srcLabel,
			Confidence:   conf,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].ChangeTracks != out[j].ChangeTracks {
			return out[i].ChangeTracks > out[j].ChangeTracks
		}
		return out[i].Canonical < out[j].Canonical
	})
	return out
}

func (s *Server) handleMergeStageArtists(w http.ResponseWriter, r *http.Request) {
	if s.getCommitState().Running {
		writeError(w, http.StatusConflict, "当前正在执行落盘/整理归档，请等待完成后再合并歌手")
		return
	}

	var body struct {
		Merges []struct {
			Canonical         string   `json:"canonical"`
			Aliases           []string `json:"aliases"`
			UpdateAlbumArtist bool     `json:"update_album_artist"`
		} `json:"merges"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "无效的 JSON 请求")
		return
	}
	if len(body.Merges) == 0 {
		writeError(w, http.StatusBadRequest, "请先选择至少一组需要合并的歌手")
		return
	}

	stagedCount := 0
	groupsApplied := 0
	touchedTracks := make(map[string]bool)

	for _, m := range body.Merges {
		canon := strings.TrimSpace(m.Canonical)
		if canon == "" {
			continue
		}
		aliasSet := make(map[string]bool)
		var aliasList []string
		for _, a := range m.Aliases {
			a = strings.TrimSpace(a)
			if a == "" || a == canon || aliasSet[a] {
				continue
			}
			aliasSet[a] = true
			aliasList = append(aliasList, a)
		}
		if len(aliasList) == 0 {
			continue
		}

		tracks, err := s.store.ListTracksMatchingArtists(aliasList, m.UpdateAlbumArtist)
		if err != nil {
			continue
		}

		groupChanged := 0
		for _, tr := range tracks {
			origArtist := strings.TrimSpace(tr.Artist)
			origAlbumArtist := strings.TrimSpace(tr.AlbumArtist)

			artistMatches := aliasSet[origArtist]
			albumArtistMatches := m.UpdateAlbumArtist && (aliasSet[origAlbumArtist] || (artistMatches && (origAlbumArtist == "" || origAlbumArtist == origArtist)))
			if !artistMatches && !albumArtistMatches {
				continue
			}

			prop := model.TagFields{
				Title:       tr.Title,
				Artist:      tr.Artist,
				Album:       tr.Album,
				AlbumArtist: tr.AlbumArtist,
				Year:        tr.Year,
				TrackNumber: tr.TrackNumber,
				DiscNumber:  tr.DiscNumber,
				Genre:       tr.Genre,
				Lyrics:      tr.Lyrics,
			}
			acc := model.FieldAcceptance{
				"title": false, "artist": false, "album": false, "album_artist": false,
				"year": false, "track_number": false, "disc_number": false, "genre": false,
				"lyrics": false, "cover": false,
			}
			coverBlob := ""
			targetFileName := ""
			targetRelPath := ""

			if tr.Staged != nil {
				prop = tr.Staged.Proposed
				if tr.Staged.AcceptedFields != nil {
					for k, v := range tr.Staged.AcceptedFields {
						acc[k] = v
					}
				}
				coverBlob = tr.Staged.CoverTempBlob
				targetFileName = tr.Staged.TargetFileName
				targetRelPath = tr.Staged.TargetRelPath
			}

			if artistMatches {
				prop.Artist = canon
				acc["artist"] = true
			}
			if albumArtistMatches {
				prop.AlbumArtist = canon
				acc["album_artist"] = true
			}

			if err := s.store.UpsertStagedChange(model.StagedChange{
				TrackID:        tr.ID,
				Source:         "歌手归一化 (" + canon + ")",
				Confidence:     100,
				Proposed:       prop,
				AcceptedFields: acc,
				CoverTempBlob:  coverBlob,
				TargetFileName: targetFileName,
				TargetRelPath:  targetRelPath,
			}); err != nil {
				continue
			}
			stageText := fmt.Sprintf("已暂存 (统一为 %s)", canon)
			_ = s.store.UpdateTrackStatus(tr.ID, "staged", stageText, "", "", 100)
			_, _ = s.store.SyncTrackStatusInLatestJob(tr.ID, "staged", stageText)
			if !touchedTracks[tr.ID] {
				touchedTracks[tr.ID] = true
				stagedCount++
			}
			groupChanged++
		}
		if groupChanged > 0 {
			groupsApplied++
		}
	}

	if latest, err := s.store.GetLatestBatchJob(); err == nil && latest != nil {
		s.jobs.Publish(model.SSEEvent{Type: "job_update", JobID: latest.ID, Payload: latest})
	}
	s.jobs.Publish(model.SSEEvent{Type: "scan_update", Payload: map[string]any{"done": true, "artist_merged": stagedCount}})

	logger.Module("artist").Info("歌手别名批量归一化已加入暂存区",
		"groups_applied", groupsApplied,
		"staged_tracks", stagedCount,
	)

	writeJSON(w, http.StatusOK, map[string]any{
		"groups_applied": groupsApplied,
		"staged_count":   stagedCount,
	})
}
