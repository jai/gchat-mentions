package urgent

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
)

func TestQuietHoursHoldSendsOnceAtTheEnd(t *testing.T) {
	f := &flakyDoer{replayHarness: newReplayHarness(t)}
	f.settings.Location = time.FixedZone("ICT", 7*3600)
	f.settings.QuietHours = &config.QuietHoursConfig{Start: 22, End: 7, Hold: true}

	// 22:30 local, more than max_age before 07:00.
	sent := utc(15, 30, 0)
	if s := f.poll(sent.Add(time.Minute), human("m1", sent)); s.Held != 1 || s.Retry != 0 || s.Undelivered != 0 || len(f.posts) != 0 {
		t.Fatalf("in quiet hours: %+v posts=%d", s, len(f.posts))
	}
	// Not decided again, and not dropped, while it waits.
	if s := f.poll(utc(23, 55, 0), human("m1", sent)); s.Held != 1 || s.Classified != 0 || s.Stale != 0 || len(f.posts) != 0 {
		t.Fatalf("late in quiet hours: %+v posts=%d", s, len(f.posts))
	}
	end := utc(24, 0, 0)
	if s := f.poll(end); s.Escalations != 1 || s.Held != 0 || len(f.posts) != 1 {
		t.Fatalf("after quiet hours: %+v posts=%d", s, len(f.posts))
	}
	if s := f.poll(end.Add(20*time.Minute), human("m1", sent)); s.New != 0 || len(f.posts) != 1 {
		t.Fatalf("paged twice: %+v posts=%d", s, len(f.posts))
	}
}

func TestQuietHoursWithoutHoldSendAtOnce(t *testing.T) {
	f := &flakyDoer{replayHarness: newReplayHarness(t)}
	f.settings.Location = time.UTC
	f.settings.QuietHours = &config.QuietHoursConfig{Start: 9, End: 17}
	if s := f.poll(utc(10, 0, 0), human("m1", utc(9, 59, 0))); s.Escalations != 1 || s.Held != 0 {
		t.Fatalf("summary: %+v", s)
	}
}

func TestQuietHoursEnd(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	qh := &config.QuietHoursConfig{Start: 22, End: 7}
	want := time.Date(2026, 12, 2, 7, 0, 0, 0, loc)
	for _, now := range []time.Time{time.Date(2026, 12, 1, 22, 0, 0, 0, loc), time.Date(2026, 12, 2, 6, 59, 0, 0, loc)} {
		if got := quietHoursEnd(now, loc, qh); !got.Equal(want) {
			t.Fatalf("end after %s = %s, want %s", now, got, want)
		}
	}
}

func TestCheckGetReportsARejectedWebhook(t *testing.T) {
	f := &flakyDoer{replayHarness: newReplayHarness(t), alertsDown: true}
	f.settings.Reminders = nil
	f.settings.Escalation.Webhook.CheckGet = true
	if s := f.poll(utc(10, 0, 0)); s.EscalationError != "HTTP 400" {
		t.Fatalf("summary: %+v", s)
	}
}

func TestNetworkErrorHidesTheURL(t *testing.T) {
	err := networkError(&url.Error{Op: "Post", URL: "https://hooks.example/secret", Err: errors.New("timeout")})
	if err.Error() != "network: timeout" {
		t.Fatalf("got %q", err)
	}
}
