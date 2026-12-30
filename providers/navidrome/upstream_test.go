package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func verifySubsonicAuth(t *testing.T, r *http.Request, wantUser, wantPass string) {
	t.Helper()
	q := r.URL.Query()
	if q.Get("u") != wantUser {
		t.Fatalf("unexpected user %q, want %q", q.Get("u"), wantUser)
	}
	salt := q.Get("s")
	tok := q.Get("t")
	if salt == "" || tok == "" {
		t.Fatalf("missing salt or token in query")
	}
	sum := md5.Sum([]byte(wantPass + salt))
	if tok != hex.EncodeToString(sum[:]) {
		t.Fatalf("invalid MD5 token %q for salt %q", tok, salt)
	}
}

func makePNGBytes(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 60, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestConfigFlexBoolUnmarshal(t *testing.T) {
	var cfg1 Config
	if err := json.Unmarshal([]byte(`{"server_url":"https://a.com","username":"u","password":"p","insecure_skip_verify":"true"}`), &cfg1); err != nil {
		t.Fatalf("unmarshal string bool failed: %v", err)
	}
	if !bool(cfg1.InsecureSkipVerify) {
		t.Fatalf("expected InsecureSkipVerify=true")
	}

	var cfg2 Config
	if err := json.Unmarshal([]byte(`{"server_url":"https://a.com","username":"u","password":"p","insecure_skip_verify":"false"}`), &cfg2); err != nil {
		t.Fatalf("unmarshal string false failed: %v", err)
	}
	if bool(cfg2.InsecureSkipVerify) {
		t.Fatalf("expected InsecureSkipVerify=false")
	}
}

func TestNavidromeUpstreamFullFlow(t *testing.T) {
	const (
		user = "0xhelium"
		pass = "secret-pass"
	)
	pngBytes := makePNGBytes(32, 32)
	audioPayload := []byte("fLaC-fake-lossless-audio-payload-1234567890")
	mp3Payload := []byte("ID3-fake-mp3-320k-payload")

	forbidDownload := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifySubsonicAuth(t, r, user, pass)
		switch r.URL.Path {
		case "/rest/ping.view":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok","version":"1.16.1","type":"navidrome","serverVersion":"0.55.0","openSubsonic":true}}`))
		case "/rest/search3.view":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok","version":"1.16.1","searchResult3":{"song":[` +
				`{"id":"song-1","title":"千里之外","album":"依然范特西","artist":"周杰伦 / 费玉清","artists":[{"id":"a1","name":"周杰伦"},{"id":"a2","name":"费玉清"}],"coverArt":"al-1","size":43,"bitRate":980,"suffix":"flac"}` +
				`]}}}`))
		case "/rest/getSong.view":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok","version":"1.16.1","song":` +
				`{"id":"song-1","title":"千里之外","album":"依然范特西","artist":"周杰伦 / 费玉清","coverArt":"al-1","size":43,"bitRate":980,"suffix":"flac"}` +
				`}}`))
		case "/rest/download.view":
			if forbidDownload {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"subsonic-response":{"status":"failed","version":"1.16.1","error":{"code":50,"message":"User is not authorized for download"}}}`))
				return
			}
			w.Header().Set("Content-Type", "audio/flac")
			_, _ = w.Write(audioPayload)
		case "/rest/stream.view":
			if r.URL.Query().Get("format") == "raw" {
				w.Header().Set("Content-Type", "audio/flac")
				_, _ = w.Write(audioPayload)
				return
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(mp3Payload)
		case "/rest/getLyricsBySongId.view":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"subsonic-response":{"status":"ok","version":"1.16.1","lyricsList":{"structuredLyrics":[` +
				`{"lang":"zho","synced":true,"line":[{"start":12340,"value":"屋檐如悬崖"}]},` +
				`{"lang":"eng","synced":true,"line":[{"start":12340,"value":"The eaves like a cliff"}]}` +
				`]}}}`))
		case "/rest/getCoverArt.view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	up, err := NewUpstream(Config{
		ServerURL: srv.URL + "/rest", // also verifies accidental /rest suffix stripping
		Username:  user,
		Password:  pass,
	})
	if err != nil {
		t.Fatalf("NewUpstream failed: %v", err)
	}

	ctx := context.Background()

	// 1. Test connection
	msg, perr := up.Test(ctx)
	if perr != nil || !strings.Contains(msg, "navidrome") {
		t.Fatalf("Test failed: msg=%q err=%v", msg, perr)
	}

	// 2. Search
	cands, perr := up.Search(ctx, SearchRequest{Source: "navidrome", Keyword: "千里之外", Limit: 10, Page: 1})
	if perr != nil || len(cands) != 1 {
		t.Fatalf("Search failed: cands=%+v err=%v", cands, perr)
	}
	if !reflect.DeepEqual(cands[0].Artists, []string{"周杰伦", "费玉清"}) || cands[0].PicID != "al-1" || cands[0].LyricID != "song-1" {
		t.Fatalf("unexpected candidate: %+v", cands[0])
	}

	// 3. Resolve & Download raw
	plan, perr := up.Resolve(ctx, ResolveRequest{Source: "navidrome", RemoteID: "song-1", QualityID: "raw"})
	if perr != nil || plan.Audio.FormatHint != "flac" || plan.Audio.BitrateKbps != 980 || plan.Audio.SizeBytes != 43 {
		t.Fatalf("Resolve raw failed: plan=%+v err=%v", plan, perr)
	}
	resp, perr := up.OpenMedia(ctx, plan.RemoteID, plan.QualityID)
	if perr != nil {
		t.Fatalf("OpenMedia raw failed: %v", perr)
	}
	gotRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(gotRaw, audioPayload) {
		t.Fatalf("unexpected raw audio bytes")
	}

	// 4. Fallback to stream.view?format=raw when download.view returns Subsonic error 50
	forbidDownload = true
	resp2, perr := up.OpenMedia(ctx, "song-1", "raw")
	if perr != nil {
		t.Fatalf("OpenMedia raw fallback failed: %v", perr)
	}
	gotFallback, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if !bytes.Equal(gotFallback, audioPayload) {
		t.Fatalf("unexpected fallback audio bytes")
	}

	// 5. Transcoded MP3 320K
	plan320, perr := up.Resolve(ctx, ResolveRequest{Source: "navidrome", RemoteID: "song-1", QualityID: "320"})
	if perr != nil || plan320.Audio.FormatHint != "mp3" || plan320.Audio.BitrateKbps != 320 {
		t.Fatalf("Resolve 320 failed: %+v %v", plan320, perr)
	}
	resp3, perr := up.OpenMedia(ctx, "song-1", "320")
	if perr != nil {
		t.Fatalf("OpenMedia 320 failed: %v", perr)
	}
	gotMP3, _ := io.ReadAll(resp3.Body)
	resp3.Body.Close()
	if !bytes.Equal(gotMP3, mp3Payload) {
		t.Fatalf("unexpected 320k audio bytes")
	}

	// 6. Lyrics
	lrc, perr := up.FetchLyrics(ctx, "song-1")
	if perr != nil || lrc.Text != "[00:12.34]屋檐如悬崖" || lrc.Translation != "[00:12.34]The eaves like a cliff" {
		t.Fatalf("FetchLyrics unexpected: %+v err=%v", lrc, perr)
	}

	// 7. Artwork
	art, ct, perr := up.FetchArtwork(ctx, "al-1")
	if perr != nil || ct != "image/png" || !bytes.Equal(art, pngBytes) {
		t.Fatalf("FetchArtwork unexpected: ct=%q len=%d err=%v", ct, len(art), perr)
	}
}
