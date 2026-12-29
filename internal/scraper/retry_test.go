package scraper

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDoWithRetryOnHTTP429AndNeteaseCode(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`rate limited`))
			return
		}
		if n == 2 {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"code":-460,"msg":"cheating"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":200,"result":{"songs":[]}}`))
	}))
	defer srv.Close()

	lim := NewRateLimiter(10 * time.Millisecond)
	pol := RetryPolicy{
		MaxRetries:  3,
		BaseBackoff: 20 * time.Millisecond,
		MaxBackoff:  100 * time.Millisecond,
	}

	res, err := DoWithRetry(
		context.Background(),
		srv.Client(),
		lim,
		"测试网易云",
		pol,
		func() (*http.Request, error) {
			return http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
		},
		neteaseBodyRateLimitCheck,
	)
	if err != nil {
		t.Fatalf("expected retry to succeed, got err: %v", err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("expected status 200, got %d", res.StatusCode)
	}
	if res.Retries != 2 {
		t.Fatalf("expected 2 retries, got %d", res.Retries)
	}
	if hits.Load() != 3 {
		t.Fatalf("expected 3 total HTTP attempts, got %d", hits.Load())
	}
}

func TestRateLimiterPenalizeAndSetInterval(t *testing.T) {
	lim := NewRateLimiter(30 * time.Millisecond)
	lim.SetInterval(10 * time.Millisecond) // must not drop below minBase (30ms)

	if err := lim.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	lim.Penalize(80 * time.Millisecond)
	start := time.Now()
	if err := lim.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 70*time.Millisecond {
		t.Fatalf("expected penalized wait >= 70ms, got %v", elapsed)
	}
}
