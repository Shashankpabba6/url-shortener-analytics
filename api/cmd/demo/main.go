// demo seeds a few links with 30 days of realistic historical clicks so the dashboard has
// something to show. Usage: DATABASE_URL=... BOOTSTRAP_API_KEY=... go run ./cmd/demo
package main

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"os"
	"time"

	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/analytics"
	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/store"
)

func pick[T any](r *rand.Rand, items []T, weights []float64) T {
	total := 0.0
	for _, w := range weights {
		total += w
	}
	x := r.Float64() * total
	for i, w := range weights {
		if x -= w; x <= 0 {
			return items[i]
		}
	}
	return items[len(items)-1]
}

func main() {
	ctx := context.Background()
	st, err := store.Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		panic(err)
	}
	defer st.Close()
	key := os.Getenv("BOOTSTRAP_API_KEY")
	if err := st.EnsureAPIKey(ctx, "bootstrap", key); err != nil {
		panic(err)
	}
	keyID, _ := st.APIKeyID(ctx, key)
	r := rand.New(rand.NewSource(7))
	today := time.Now()
	if v := os.Getenv("DEMO_NOW"); v != "" { // same pinned clock as the server
		if t, err := time.Parse("2006-01-02", v); err == nil {
			today = t.Add(20 * time.Hour)
		}
	}

	links := []struct {
		alias, url string
		base       float64 // clicks/day
		launchDay  int     // days ago the campaign spiked
	}{
		{"diwali-sale", "https://shop.example.in/sale/diwali?utm_source=sms", 140, 24},
		{"webinar-oct", "https://events.example.com/webinars/data-pipelines-2026", 35, 12},
		{"careers", "https://example.com/careers?team=platform", 18, 4},
	}
	refs := []string{"", "linkedin.com", "t.co", "instagram.com", "google.com", "news.ycombinator.com", "mail.google.com"}
	refW := []float64{30, 22, 14, 12, 10, 5, 7}
	devices := []string{"mobile", "desktop", "tablet"}
	browsers := map[string][]string{"mobile": {"chrome", "safari", "samsung"}, "desktop": {"chrome", "edge", "firefox", "safari"}, "tablet": {"safari", "chrome"}}
	countries := []string{"IN", "US", "GB", "AE", "SG", "DE", ""}
	cW := []float64{55, 15, 7, 6, 5, 4, 8}

	for _, l := range links {
		link, err := st.CreateLink(ctx, keyID, l.alias, l.url, true, nil)
		if err != nil {
			fmt.Println("skip", l.alias, err)
			continue
		}
		var clicks []analytics.Click
		for d := 29; d >= 0; d-- {
			day := today.AddDate(0, 0, -d)
			// a launch spike that decays, plus weekly seasonality
			spike := 0.0
			if d <= l.launchDay {
				spike = 3 * math.Exp(-float64(l.launchDay-d)/3)
			}
			weekly := 1.0
			if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
				weekly = 0.7
			}
			n := int(l.base * weekly * (0.4 + spike) * (0.8 + 0.4*r.Float64()))
			for i := 0; i < n; i++ {
				dev := pick(r, devices, []float64{68, 28, 4})
				ts := time.Date(day.Year(), day.Month(), day.Day(), r.Intn(24), r.Intn(60), r.Intn(60), 0, time.Local)
				if ts.After(today) {
					continue
				}
				clicks = append(clicks, analytics.Click{
					LinkID: link.ID, ClickedAt: ts, Visitor: fmt.Sprintf("v%d", r.Intn(n*3/4+1)),
					Referrer: pick(r, refs, refW), Device: dev, Browser: browsers[dev][r.Intn(len(browsers[dev]))],
					Country: pick(r, countries, cW),
				})
			}
		}
		if err := st.InsertClicks(ctx, clicks); err != nil {
			panic(err)
		}
		fmt.Printf("/%s: %d clicks\n", l.alias, len(clicks))
	}
}
