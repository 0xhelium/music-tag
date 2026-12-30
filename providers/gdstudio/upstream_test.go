package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGDStudioUpstreamProtocolTranslation(t *testing.T) {
	var artURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/img":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', 1, 2, 3})
			return
		}
		switch q.Get("types") {
		case "search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":"287749","name":"天黑黑","artist":["孙燕姿"],"album":"同名专辑","pic_id":"p1","lyric_id":"l1","source":"netease"}]`))
		case "url":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"url":"` + artURL + `","br":"320","size":2048}`))
		case "pic":
			_, _ = w.Write([]byte(`{"url":"` + artURL + `"}`))
		case "lyric":
			_, _ = w.Write([]byte(`{"lyric":"[00:00.00]你好","tlyric":"[00:00.00]hello"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	artURL = srv.URL + "/img"

	u, err := newUpstreamWithRules(Config{APIBaseURL: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cands, perr := u.Search(context.Background(), SearchRequest{Source: "netease", Keyword: "天黑黑", Limit: 3})
	if perr != nil || len(cands) != 1 || cands[0].RemoteID != "287749" || cands[0].Title != "天黑黑" ||
		len(cands[0].Artists) != 1 || cands[0].Artists[0] != "孙燕姿" || cands[0].PicID != "p1" || cands[0].Source != "netease" {
		t.Fatalf("unexpected search translation: cands=%+v err=%v", cands, perr)
	}
	plan, perr := u.Resolve(context.Background(), ResolveRequest{Source: "netease", RemoteID: "287749", QualityID: "320"})
	if perr != nil || plan == nil || plan.URL != artURL || plan.Audio.BitrateKbps != 320 || plan.Audio.SizeBytes != 2048*1024 {
		t.Fatalf("unexpected resolve translation: %+v err=%v", plan, perr)
	}
	lyr, perr := u.FetchLyrics(context.Background(), "netease", "l1")
	if perr != nil || lyr == nil || !strings.Contains(lyr.Text, "你好") || !strings.Contains(lyr.Translation, "hello") {
		t.Fatalf("unexpected lyric translation: %+v err=%v", lyr, perr)
	}
	img, perr := u.FetchArtwork(context.Background(), "netease", "p1")
	if perr != nil || len(img) == 0 {
		t.Fatalf("unexpected artwork fetch: len=%d err=%v", len(img), perr)
	}
	if _, perr := u.Search(context.Background(), SearchRequest{Source: "unknown", Keyword: "x"}); perr == nil || perr.Code != "UNSUPPORTED_SOURCE" {
		t.Fatalf("expected unsupported source error, got %+v", perr)
	}
}

func TestRateLimiterSharedWindows(t *testing.T) {
	l := NewRateLimiter([]RateRule{{Window: 300 * time.Millisecond, Limit: 2}})
	ctx := context.Background()
	if err := l.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	shortCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if err := l.Wait(shortCtx); err == nil {
		t.Fatalf("third call should be rate limited within the window")
	}
	longCtx, cancel2 := context.WithTimeout(ctx, 2*time.Second)
	defer cancel2()
	if err := l.Wait(longCtx); err != nil {
		t.Fatalf("slot should open after window: %v", err)
	}
}
