package urgent

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jai/gchat-mentions/internal/gchat"
)

// flakyDoer fails the classifier or the alert POST on demand and otherwise uses the harness.
type flakyDoer struct {
	*replayHarness
	classifierDown, alertsDown bool
}

func (f *flakyDoer) Do(req *http.Request) (*http.Response, error) {
	isAlerts := req.URL.Host == "alerts.example.test"
	if (isAlerts && f.alertsDown) || (!isAlerts && f.classifierDown) {
		return jsonResponse(400, "down"), nil
	}
	return f.replayHarness.Do(req)
}

func (f *flakyDoer) poll(at time.Time, msgs ...gchat.Message) *gchat.UrgentSummary {
	f.t.Helper()
	report := &gchat.Report{CheckedAt: at, Spaces: []gchat.SpaceMentions{{
		SpaceID: "spaces/OPS", SpaceName: "Ops", SpaceType: "SPACE", Mentions: msgs,
	}}}
	sum, err := Run(context.Background(), report, f.settings, RunOptions{
		Now: func() time.Time { return at }, HTTPClient: f, RetryDelay: time.Millisecond,
	})
	if err != nil {
		f.t.Fatalf("Run: %v", err)
	}
	return sum
}

func human(id string, at time.Time) gchat.Message {
	return gchat.Message{ID: id, SpaceID: "spaces/OPS", Sender: "Bob", Text: "@Alice prod down " + id, Time: at}
}

func TestClassifierOutageIsRetried(t *testing.T) {
	f := &flakyDoer{replayHarness: newReplayHarness(t), classifierDown: true}
	if s := f.poll(utc(10, 0, 0), human("m1", utc(9, 59, 0))); s.ProviderErrors == 0 || s.Retry != 1 || s.Escalations != 0 {
		t.Fatalf("outage summary: %+v", s)
	}
	f.classifierDown = false
	// The message is no longer in the poll: it must come back from the pending file.
	if s := f.poll(utc(10, 5, 0)); s.Escalations != 1 || s.Retry != 0 {
		t.Fatalf("recovery summary: %+v", s)
	}
	if s := f.poll(utc(10, 20, 0), human("m1", utc(9, 59, 0))); s.New != 0 || len(f.posts) != 1 {
		t.Fatalf("paged %d times, summary %+v", len(f.posts), s)
	}
}

func TestUndeliveredAlertIsRetriedWithoutWaitingForGap(t *testing.T) {
	f := &flakyDoer{replayHarness: newReplayHarness(t), alertsDown: true}
	s := f.poll(utc(10, 0, 0), human("m1", utc(9, 59, 0)))
	if s.Undelivered != 1 || s.Retry != 1 || s.Escalations != 0 || !strings.Contains(s.EscalationError, "HTTP 400") {
		t.Fatalf("outage summary: %+v", s)
	}
	f.alertsDown = false
	if s := f.poll(utc(10, 5, 0)); s.Escalations != 1 || s.EscalationError != "" || len(f.posts) != 1 {
		t.Fatalf("recovery summary: %+v posts=%d", s, len(f.posts))
	}
}

func TestRateLimitedAlertIsSentAfterGap(t *testing.T) {
	f := &flakyDoer{replayHarness: newReplayHarness(t)}
	if s := f.poll(utc(10, 0, 0), human("m1", utc(9, 58, 0)), human("m2", utc(9, 59, 0))); s.Escalations != 1 || s.Retry != 1 {
		t.Fatalf("first run: %+v", s)
	}
	if s := f.poll(utc(10, 11, 0)); s.Escalations != 1 || len(f.posts) != 2 {
		t.Fatalf("after gap: %+v posts=%d", s, len(f.posts))
	}
}
