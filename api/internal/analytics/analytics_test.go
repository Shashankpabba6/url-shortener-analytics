package analytics

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

const (
	iphone  = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
	android = "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Mobile Safari/537.36"
	edgeWin = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36 Edg/120.0"
	ipad    = "Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Safari/604.1"
)

func TestUserAgentParsing(t *testing.T) {
	cases := []struct{ ua, device, browser string }{
		{iphone, "mobile", "safari"}, {android, "mobile", "chrome"}, {edgeWin, "desktop", "edge"}, {ipad, "tablet", "safari"},
	}
	for _, c := range cases {
		if d, b := Device(c.ua), Browser(c.ua); d != c.device || b != c.browser {
			t.Errorf("%s...: got %s/%s want %s/%s", c.ua[:30], d, b, c.device, c.browser)
		}
	}
}

func TestBots(t *testing.T) {
	for _, ua := range []string{"Slackbot-LinkExpanding 1.0", "WhatsApp/2.23", "facebookexternalhit/1.1", "curl/8.4.0", "Googlebot/2.1", ""} {
		if !IsBot(ua) {
			t.Errorf("%q should be a bot", ua)
		}
	}
	if IsBot(iphone) {
		t.Error("iPhone Safari is not a bot")
	}
}

func TestReferrerHostDropsPathAndQuery(t *testing.T) {
	if got := ReferrerHost("https://www.Linkedin.com/feed/?token=secret"); got != "linkedin.com" {
		t.Errorf("got %q", got)
	}
}

func TestVisitorHashRotatesDaily(t *testing.T) {
	d1 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	a := VisitorHash("salt", "1.2.3.4", iphone, d1)
	if a != VisitorHash("salt", "1.2.3.4", iphone, d1.Add(5*time.Hour)) {
		t.Error("same visitor, same day must hash the same")
	}
	if a == VisitorHash("salt", "1.2.3.4", iphone, d1.Add(24*time.Hour)) {
		t.Error("hash must change the next day")
	}
	if a == VisitorHash("other-salt", "1.2.3.4", iphone, d1) {
		t.Error("salt must matter")
	}
}

func TestClientIPAndCountry(t *testing.T) {
	r := httptest.NewRequest("GET", "/x", nil)
	r.RemoteAddr = "10.0.0.5:5555"
	r.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.5")
	r.Header.Set("CF-IPCountry", "in")
	if ClientIP(r, false) != "10.0.0.5" || ClientIP(r, true) != "203.0.113.9" {
		t.Error("X-Forwarded-For must only be trusted behind our proxy")
	}
	if Country(r) != "IN" {
		t.Error("country header")
	}
}

type sliceSink struct {
	mu      sync.Mutex
	batches [][]Click
}

func (s *sliceSink) InsertClicks(_ context.Context, c []Click) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches = append(s.batches, append([]Click(nil), c...))
	return nil
}

func TestRecorderBatchesAndFlushesOnClose(t *testing.T) {
	sink := &sliceSink{}
	r := NewRecorder(sink, 100, 10, time.Hour)
	for i := 0; i < 25; i++ {
		r.Record(Click{LinkID: 1})
	}
	r.Close()
	total := 0
	for _, b := range sink.batches {
		total += len(b)
	}
	if total != 25 || len(sink.batches) != 3 {
		t.Fatalf("got %d clicks in %d batches, want 25 in 3 (10+10+5)", total, len(sink.batches))
	}
	r.Record(Click{}) // after close: dropped, not a panic
	if _, dropped := r.Stats(); dropped != 1 {
		t.Errorf("dropped = %d", dropped)
	}
}

type slowSink struct{ release chan struct{} }

func (s *slowSink) InsertClicks(context.Context, []Click) error { <-s.release; return nil }

func TestRecorderNeverBlocksWhenFull(t *testing.T) {
	sink := &slowSink{release: make(chan struct{})}
	r := NewRecorder(sink, 5, 1, time.Hour)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			r.Record(Click{})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Record blocked while the database was stuck")
	}
	if _, dropped := r.Stats(); dropped < 900 {
		t.Errorf("expected most clicks dropped, got %d", dropped)
	}
	close(sink.release)
	r.Close()
}
