package urgent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
	"github.com/jai/gchat-mentions/internal/gchat"
)

// expectedTransitions is written out independently of groupTransitions so a change to the
// table must be made in both places.
var expectedTransitions = map[[2]string][2]string{
	{"no_alert", "escalating_reminder"}:    {"open", "escalate"},
	{"no_alert", "low_reminder"}:           {"cleared", "suppress"},
	{"open", "escalating_reminder"}:        {"open", "suppress"},
	{"open", "raised_reminder"}:            {"open", "escalate"},
	{"open", "low_reminder"}:               {"cleared", "suppress"},
	{"open", "alert_closed"}:               {"acked_quiet", "none"},
	{"open", "alert_lost"}:                 {"no_alert", "none"},
	{"acked_quiet", "escalating_reminder"}: {"acked_quiet", "suppress"},
	{"acked_quiet", "raised_reminder"}:     {"open", "escalate"},
	{"acked_quiet", "low_reminder"}:        {"cleared", "suppress"},
	{"acked_quiet", "quiet_elapsed"}:       {"no_alert", "none"},
	{"cleared", "escalating_reminder"}:     {"open", "escalate"},
	{"cleared", "low_reminder"}:            {"cleared", "suppress"},
}

func TestGroupTransitionTableExhaustive(t *testing.T) {
	valid := 0
	for _, s := range GroupStates {
		for _, e := range GroupEvents {
			to, action, err := NextGroupState(s, e)
			want, ok := expectedTransitions[[2]string{string(s), string(e)}]
			if !ok {
				if err == nil {
					t.Errorf("%s --%s--> accepted (to %s), want rejected", s, e, to)
				}
				if to != s || action != ActionNone {
					t.Errorf("rejected %s --%s--> changed state to %s/%s", s, e, to, action)
				}
				continue
			}
			valid++
			if err != nil {
				t.Errorf("%s --%s--> rejected: %v", s, e, err)
				continue
			}
			if string(to) != want[0] || string(action) != want[1] {
				t.Errorf("%s --%s--> = %s/%s, want %s/%s", s, e, to, action, want[0], want[1])
			}
		}
	}
	if valid != len(expectedTransitions) {
		t.Fatalf("checked %d valid transitions, want %d", valid, len(expectedTransitions))
	}
	if _, _, err := NextGroupState("bogus", EventLowReminder); err == nil {
		t.Fatal("unknown state accepted")
	}
}

func TestGroupTransitionInvariants(t *testing.T) {
	for _, s := range GroupStates {
		for _, e := range GroupEvents {
			to, action, err := NextGroupState(s, e)
			if err != nil {
				continue
			}
			if action == ActionEscalate && to != StateOpen {
				t.Errorf("%s --%s--> escalates into %s; escalation must open", s, e, to)
			}
			isReminder := e == EventEscalatingReminder || e == EventRaisedReminder || e == EventLowReminder
			if isReminder == (action == ActionNone) {
				t.Errorf("%s --%s--> action %s: reminders act, bookkeeping does not", s, e, action)
			}
			if e == EventLowReminder && to != StateCleared {
				t.Errorf("%s --%s--> %s; a low reminder must clear", s, e, to)
			}
		}
	}
	// Every state is reachable from no_alert.
	reached := map[GroupState]bool{StateNoAlert: true}
	frontier := []GroupState{StateNoAlert}
	for len(frontier) > 0 {
		s := frontier[0]
		frontier = frontier[1:]
		for _, e := range GroupEvents {
			if to, _, err := NextGroupState(s, e); err == nil && !reached[to] {
				reached[to] = true
				frontier = append(frontier, to)
			}
		}
	}
	for _, s := range GroupStates {
		if !reached[s] {
			t.Errorf("state %s unreachable from no_alert", s)
		}
	}
}

// TestGroupRandomSequencesNeverDoubleEscalate drives random valid event sequences and checks
// that a repeat reminder escalates again only after a close+quiet, a lost alert, or a clear;
// only a severity raise may escalate an open or quiet subject.
func TestGroupRandomSequencesNeverDoubleEscalate(t *testing.T) {
	rng := rand.New(rand.NewSource(20261210))
	for run := 0; run < 2000; run++ {
		state := StateNoAlert
		rearmed := true
		for step := 0; step < 60; step++ {
			e := GroupEvents[rng.Intn(len(GroupEvents))]
			to, action, err := NextGroupState(state, e)
			if err != nil {
				if to != state {
					t.Fatalf("rejected event moved state")
				}
				continue
			}
			if e == EventRaisedReminder {
				if action != ActionEscalate || to != StateOpen {
					t.Fatalf("raise from %s did not escalate into open", state)
				}
			} else if action == ActionEscalate {
				if !rearmed {
					t.Fatalf("run %d step %d: second escalation without re-arm (%s --%s-->)", run, step, state, e)
				}
			}
			if action == ActionEscalate {
				rearmed = false
			}
			if to == StateNoAlert || to == StateCleared {
				rearmed = true
			}
			state = to
		}
	}
}

func testReminderSettings(t *testing.T) *ReminderSettings {
	t.Helper()
	rs, err := resolveReminderSettings(&config.ReminderGroupsConfig{
		AlertStatusPath: "/alerts?status=all",
		Rules: []config.ReminderRuleConfig{{
			Name:               "status-bump",
			Senders:            []string{"IncidentBot"},
			Pattern:            `Status bump: (?P<key>\d+)\*?\s+(?P<severity>[A-Za-z]+)\.`,
			EscalateSeverities: []string{"Critical", "major"},
		}},
	})
	if err != nil {
		t.Fatalf("resolveReminderSettings: %v", err)
	}
	return rs
}

func bumpText(incident, severity string) string {
	return "@Alice *Status bump: " + incident + "* " + severity +
		". Last Grafana touch Thu 10 Dec 12:18. Post one status line in Grafana. A reply here does not clear the clock."
}

func TestMatchReminder(t *testing.T) {
	rs := testReminderSettings(t)
	cases := []struct {
		name, sender, text string
		match              bool
		subject            string
		event              GroupEvent
	}{
		{"critical bump", "IncidentBot", bumpText("4242", "Critical"), true, "4242", EventEscalatingReminder},
		{"major bump case-insensitive", "IncidentBot", bumpText("17", "MAJOR"), true, "17", EventEscalatingReminder},
		{"minor bump clears", "IncidentBot", bumpText("4242", "Minor"), true, "4242", EventLowReminder},
		{"human quoting a bump", "Bob", bumpText("4242", "Critical"), false, "", ""},
		{"bot non-reminder", "IncidentBot", "Investigation is active; customer impact is not confirmed.", false, "", ""},
		{"human question in thread", "Carol", "@Alice can you confirm legal counsel?", false, "", ""},
	}
	for _, tc := range cases {
		m, ok := rs.MatchReminder(gchat.Message{SpaceID: "spaces/S", Sender: tc.sender, Text: tc.text})
		if ok != tc.match {
			t.Errorf("%s: match=%t, want %t", tc.name, ok, tc.match)
			continue
		}
		if ok && (m.Subject != tc.subject || m.Event != tc.event || m.Key != "status-bump|spaces/S|"+tc.subject) {
			t.Errorf("%s: got %+v", tc.name, m)
		}
	}
	var nilRS *ReminderSettings
	if _, ok := nilRS.MatchReminder(gchat.Message{Sender: "IncidentBot", Text: bumpText("1", "Critical")}); ok {
		t.Error("nil settings matched")
	}
}

func TestResolveReminderSettingsValidation(t *testing.T) {
	bad := []config.ReminderRuleConfig{
		{Name: "", Senders: []string{"B"}, Pattern: `(?P<key>\d+)`},
		{Name: "x", Senders: nil, Pattern: `(?P<key>\d+)`},
		{Name: "x", Senders: []string{"B"}, Pattern: `(\d+)`},
		{Name: "x", Senders: []string{"B"}, Pattern: `(?P<key>`},
	}
	for i, r := range bad {
		if _, err := resolveReminderSettings(&config.ReminderGroupsConfig{Rules: []config.ReminderRuleConfig{r}}); err == nil {
			t.Errorf("case %d accepted: %+v", i, r)
		}
	}
	dup := config.ReminderRuleConfig{Name: "x", Senders: []string{"B"}, Pattern: `(?P<key>\d+)`}
	if _, err := resolveReminderSettings(&config.ReminderGroupsConfig{Rules: []config.ReminderRuleConfig{dup, dup}}); err == nil {
		t.Error("duplicate rule names accepted")
	}
	rs, err := resolveReminderSettings(&config.ReminderGroupsConfig{Rules: []config.ReminderRuleConfig{dup}})
	if err != nil || rs.QuietAfterClose != 4*time.Hour || rs.OpenMaxAge != 12*time.Hour {
		t.Fatalf("defaults: %+v %v", rs, err)
	}
	if rs, err := resolveReminderSettings(nil); rs != nil || err != nil {
		t.Fatal("nil config should disable grouping")
	}
}

func TestPlanReminderBookkeeping(t *testing.T) {
	rs := testReminderSettings(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 10, 10, 0, 47, 0, time.UTC)
	crit, _ := rs.MatchReminder(gchat.Message{SpaceID: "spaces/S", Sender: "IncidentBot", Text: bumpText("1", "Critical")})
	msgAt := func(d time.Duration) gchat.Message {
		return gchat.Message{ID: fmt.Sprintf("m-%d", d), Time: t0.Add(d)}
	}
	open := ReminderGroupRecord{State: StateOpen, AlertID: "a1", OpenedAt: t0, LastMessageAt: t0}
	unknown := func(context.Context, string) (AlertStatus, error) { return AlertStatus{}, errors.New("down") }
	active := func(context.Context, string) (AlertStatus, error) { return AlertStatus{Found: true, Active: true}, nil }
	closedAt := t0.Add(15 * time.Minute)
	closed := func(context.Context, string) (AlertStatus, error) {
		return AlertStatus{Found: true, ClosedAt: closedAt}, nil
	}

	cases := []struct {
		name   string
		rec    ReminderGroupRecord
		msg    gchat.Message
		now    time.Time
		status AlertStatusFunc
		to     GroupState
		action GroupAction
		steps  []GroupEvent
	}{
		{"first bump escalates", ReminderGroupRecord{}, msgAt(0), t0, nil, StateOpen, ActionEscalate, []GroupEvent{EventEscalatingReminder}},
		{"open, still active", open, msgAt(4 * time.Hour), t0.Add(4 * time.Hour), active, StateOpen, ActionSuppress, []GroupEvent{EventEscalatingReminder}},
		{"open, status unknown, young", open, msgAt(4 * time.Hour), t0.Add(4 * time.Hour), unknown, StateOpen, ActionSuppress, []GroupEvent{EventEscalatingReminder}},
		{"open, status unknown, too old", open, msgAt(12 * time.Hour), t0.Add(12 * time.Hour), unknown, StateOpen, ActionEscalate, []GroupEvent{EventAlertLost, EventEscalatingReminder}},
		{"open, no read-back, too old", open, msgAt(13 * time.Hour), t0.Add(13 * time.Hour), nil, StateOpen, ActionEscalate, []GroupEvent{EventAlertLost, EventEscalatingReminder}},
		{"closed, inside quiet", open, msgAt(4 * time.Hour), t0.Add(4 * time.Hour), closed, StateAckedQuiet, ActionSuppress, []GroupEvent{EventAlertClosed, EventEscalatingReminder}},
		{"closed, quiet over", open, msgAt(5 * time.Hour), closedAt.Add(4 * time.Hour), closed, StateOpen, ActionEscalate, []GroupEvent{EventAlertClosed, EventQuietElapsed, EventEscalatingReminder}},
		{"older reminder ignored", open, msgAt(-time.Minute), t0.Add(time.Hour), closed, StateOpen, ActionSuppress, []GroupEvent{}},
	}
	for _, tc := range cases {
		got, dec, err := rs.PlanReminder(ctx, tc.rec, crit, tc.msg, tc.now, tc.status)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got.State != tc.to || dec.Action != tc.action || fmt.Sprint(dec.Steps) != fmt.Sprint(tc.steps) {
			t.Errorf("%s: got %s/%s steps %v, want %s/%s steps %v", tc.name, got.State, dec.Action, dec.Steps, tc.to, tc.action, tc.steps)
		}
	}
}

// replayHarness runs the real Run loop against a fake chat report, classifier and alert service.
type replayHarness struct {
	t        *testing.T
	settings *Settings
	mu       sync.Mutex
	posts    []string
	alerts   map[string]map[string]string // id -> {status, closed_at}
	statusOK bool
}

func newReplayHarness(t *testing.T) *replayHarness {
	t.Helper()
	t.Setenv("TEST_TS_KEY", "ts-secret")
	env := filepath.Join(t.TempDir(), "alerts.env")
	if err := os.WriteFile(env, []byte("URL=https://alerts.example.test\nKEY=tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := ResolveSettings(config.UrgentConfig{
		Mode:        "live",
		StateDir:    t.TempDir(),
		MaxAgeHours: 6,
		RateLimit:   config.RateLimitConfig{MinGapMinutes: 10, MaxPerDay: 12},
		Providers:   []config.ProviderConfig{{Name: "ts", Type: "typesafe", APIKeyEnv: "TEST_TS_KEY"}},
		Escalation: config.EscalationConfig{Webhook: &config.WebhookConfig{
			EnvFile: env,
			URLPath: "/persistent-alerts",
			Payload: map[string]any{"title": "Urgent Chat: {{sender}} ({{space}})", "body": "{{excerpt}}"},
		}},
		ReminderGroups: &config.ReminderGroupsConfig{
			AlertStatusPath: "/persistent-alerts?status=all&limit=50",
			Rules: []config.ReminderRuleConfig{{
				Name:               "status-bump",
				Senders:            []string{"IncidentBot"},
				Pattern:            `Status bump: (?P<key>\d+)\*?\s+(?P<severity>[A-Za-z]+)\.`,
				EscalateSeverities: []string{"Critical", "Major"},
			}},
		},
	}, "Alice")
	if err != nil {
		t.Fatalf("ResolveSettings: %v", err)
	}
	return &replayHarness{t: t, settings: settings, alerts: map[string]map[string]string{}, statusOK: true}
}

func (h *replayHarness) Do(req *http.Request) (*http.Response, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if req.URL.Host != "alerts.example.test" {
		// Classifier: every message looks urgent, so only grouping can hold a reminder back.
		return jsonResponse(200, `{"model":"jev","answers":{"needs_action":{"noul":0.95},"urgent":{"noul":0.95}}}`), nil
	}
	if req.Method == http.MethodPost && req.URL.Path == "/persistent-alerts" {
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		id := fmt.Sprintf("alert-%d", len(h.posts)+1)
		h.posts = append(h.posts, fmt.Sprint(body["body"]))
		h.alerts[id] = map[string]string{"status": "active"}
		return jsonResponse(201, `{"id":"`+id+`","status":"active"}`), nil
	}
	if req.Method == http.MethodGet && req.URL.Path == "/persistent-alerts" {
		if !h.statusOK {
			return jsonResponse(503, "down"), nil
		}
		if req.URL.Query().Get("status") != "all" {
			h.t.Errorf("status query = %q", req.URL.RawQuery)
		}
		var list []map[string]string
		for id, a := range h.alerts {
			list = append(list, map[string]string{"id": id, "status": a["status"], "closed_at": a["closed_at"]})
		}
		raw, _ := json.Marshal(map[string]any{"alerts": list})
		return jsonResponse(200, string(raw)), nil
	}
	h.t.Errorf("unexpected request %s %s", req.Method, req.URL)
	return jsonResponse(404, "{}"), nil
}

func (h *replayHarness) closeAlert(id string, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.alerts[id] = map[string]string{"status": "done", "closed_at": at.Format(time.RFC3339Nano)}
}

// run delivers one message the way a scheduled poll would and returns the summary.
func (h *replayHarness) run(runAt time.Time, msg gchat.Message) *gchat.UrgentSummary {
	h.t.Helper()
	msg.SpaceID, msg.SpaceName, msg.SpaceType = "spaces/IR", "Incidents", "SPACE"
	if msg.Thread == "" {
		msg.Thread = "spaces/IR/threads/T1"
	}
	report := &gchat.Report{CheckedAt: runAt, Spaces: []gchat.SpaceMentions{{
		SpaceID: "spaces/IR", SpaceName: "Incidents", SpaceType: "SPACE", Mentions: []gchat.Message{msg},
	}}}
	sum, err := Run(context.Background(), report, h.settings, RunOptions{
		Now:        func() time.Time { return runAt },
		HTTPClient: h,
		RetryDelay: time.Millisecond,
	})
	if err != nil {
		h.t.Fatalf("Run at %s: %v", runAt, err)
	}
	return sum
}

func (h *replayHarness) state(incident string) ReminderGroupRecord {
	store := loadReminderStore(h.settings.StateDir, utc(23, 59, 59))
	return store["status-bump|spaces/IR|"+incident]
}

func bump(id string, at time.Time, severity string) gchat.Message {
	return bumpFor(id, "4242", at, severity)
}

func bumpFor(id, incident string, at time.Time, severity string) gchat.Message {
	return gchat.Message{ID: id, Sender: "IncidentBot", Text: bumpText(incident, severity), Time: at}
}

func utc(h, m, s int) time.Time { return time.Date(2026, 12, 10, h, m, s, 0, time.UTC) }

// TestReplayTwoBumpsWithEarlierAck replays the day as it happened: a Critical bump at
// 10:00:47 (polled 10:02:51, alert closed 10:17:51) and the next bump at 14:00:47 (polled
// 14:05:34). With grouping the second bump falls inside the quiet window and does not page.
func TestReplayTwoBumpsWithEarlierAck(t *testing.T) {
	h := newReplayHarness(t)

	if s := h.run(utc(10, 2, 51), bump("b1", utc(10, 0, 47), "Critical")); s.Escalations != 1 {
		t.Fatalf("10:00:47 bump: escalations=%d, want 1", s.Escalations)
	}
	if st := h.state("4242"); st.State != StateOpen || st.AlertID != "alert-1" {
		t.Fatalf("after first bump: %+v", st)
	}
	h.closeAlert("alert-1", utc(10, 17, 51))

	if s := h.run(utc(14, 5, 34), bump("b2", utc(14, 0, 47), "Critical")); s.Escalations != 0 {
		t.Fatalf("14:00:47 bump inside quiet window: escalations=%d, want 0", s.Escalations)
	}
	if st := h.state("4242"); st.State != StateAckedQuiet || !st.ClosedAt.Equal(utc(10, 17, 51)) {
		t.Fatalf("after second bump: %+v", st)
	}
	if len(h.posts) != 1 {
		t.Fatalf("alerts created = %d, want 1", len(h.posts))
	}
}

// TestReplayAckAt141242 starts from the 14:00:47 bump (alert created at the 14:05:34 poll),
// applies the 14:12:42 close, and walks the next bumps: suppressed in the quiet window,
// cleared by a Minor bump, re-armed by a later Critical one. A human message in the thread
// still escalates through the classifier.
func TestReplayAckAt141242(t *testing.T) {
	h := newReplayHarness(t)

	if s := h.run(utc(14, 5, 34), bump("b2", utc(14, 0, 47), "Critical")); s.Escalations != 1 {
		t.Fatalf("14:00:47 bump: escalations=%d, want 1", s.Escalations)
	}
	h.closeAlert("alert-1", utc(14, 12, 42))

	// A human reply in the same thread escalates as before.
	human := gchat.Message{ID: "h1", Sender: "Carol", Text: "@Alice need your call on notifying users now", Time: utc(14, 20, 0)}
	if s := h.run(utc(14, 25, 0), human); s.Escalations != 1 {
		t.Fatalf("human message: escalations=%d, want 1", s.Escalations)
	}

	// Next bump four hours later is inside the 4h quiet window after 14:12:42.
	if s := h.run(utc(18, 5, 30), bump("b3", utc(18, 0, 47), "Critical")); s.Escalations != 0 {
		t.Fatalf("18:00:47 bump: escalations=%d, want 0", s.Escalations)
	}
	if st := h.state("4242"); st.State != StateAckedQuiet {
		t.Fatalf("after 18:00:47: %+v", st)
	}

	// The quiet window has ended by 22:00:47, so a Critical bump pages once.
	if s := h.run(utc(22, 5, 30), bump("b4", utc(22, 0, 47), "Critical")); s.Escalations != 1 {
		t.Fatalf("22:00:47 bump: escalations=%d, want 1", s.Escalations)
	}
	if got := len(h.posts); got != 3 {
		t.Fatalf("alerts created = %d, want 3 (two bumps, one human)", got)
	}
	if !strings.Contains(h.posts[1], "notifying users") {
		t.Fatalf("second alert should be the human message, got %q", h.posts[1])
	}
}

func TestReplayDowngradeClears(t *testing.T) {
	h := newReplayHarness(t)
	if s := h.run(utc(14, 5, 34), bump("b2", utc(14, 0, 47), "Critical")); s.Escalations != 1 {
		t.Fatalf("first bump: %d", s.Escalations)
	}
	// Incident downgraded at 14:12; the alert is never closed. The next bump says Minor.
	if s := h.run(utc(18, 5, 30), bump("b3", utc(18, 0, 47), "Minor")); s.Escalations != 0 {
		t.Fatalf("Minor bump escalated")
	}
	if st := h.state("4242"); st.State != StateCleared || st.AlertID != "" {
		t.Fatalf("after Minor bump: %+v", st)
	}
	// Back to Major later: one new alert.
	if s := h.run(utc(22, 5, 30), bump("b4", utc(22, 0, 47), "Major")); s.Escalations != 1 {
		t.Fatalf("Major bump after clear: %d", s.Escalations)
	}
}

func TestReplayOpenAlertSuppressesWhileStatusUnavailable(t *testing.T) {
	h := newReplayHarness(t)
	h.run(utc(10, 2, 51), bump("b1", utc(10, 0, 47), "Critical"))
	h.statusOK = false
	if s := h.run(utc(14, 5, 34), bump("b2", utc(14, 0, 47), "Critical")); s.Escalations != 0 {
		t.Fatalf("open alert, status down: escalations=%d, want 0", s.Escalations)
	}
	// Past open_max_age (12h from 10:02:51) the subject re-arms even without read-back.
	if s := h.run(utc(22, 5, 30), bump("b3", utc(22, 0, 47), "Critical")); s.Escalations != 1 {
		t.Fatalf("past open_max_age: escalations=%d, want 1", s.Escalations)
	}
}

func TestReplayUndeliveredEscalationDoesNotOpen(t *testing.T) {
	h := newReplayHarness(t)
	// A human escalation two minutes earlier trips the 10-minute min gap for the bump.
	h.run(utc(13, 58, 0), gchat.Message{ID: "h0", Sender: "Carol", Text: "@Alice urgent", Time: utc(13, 57, 0), Thread: "spaces/IR/threads/T0"})
	if s := h.run(utc(14, 0, 0), bump("b2", utc(13, 59, 50), "Critical")); s.Escalations != 0 {
		t.Fatalf("rate-limited bump escalated")
	}
	if st := h.state("4242"); st.State != "" {
		t.Fatalf("undelivered escalation persisted state %+v", st)
	}
	if s := h.run(utc(18, 5, 30), bump("b3", utc(18, 0, 47), "Critical")); s.Escalations != 1 {
		t.Fatalf("next bump after undelivered: escalations=%d, want 1", s.Escalations)
	}
}

// A new incident alerts at once even while another incident's reminders are folded.
func TestReplayNewIncidentAlertsWhileAnotherIsQuiet(t *testing.T) {
	h := newReplayHarness(t)
	if s := h.run(utc(14, 5, 34), bump("b2", utc(14, 0, 47), "Critical")); s.Escalations != 1 {
		t.Fatalf("first incident: %d", s.Escalations)
	}
	h.closeAlert("alert-1", utc(14, 12, 42))
	if s := h.run(utc(14, 30, 0), bumpFor("n1", "5555", utc(14, 29, 0), "Major")); s.Escalations != 1 {
		t.Fatalf("new incident while another is quiet: escalations=%d, want 1", s.Escalations)
	}
	if s := h.run(utc(15, 5, 0), bump("b3", utc(15, 0, 47), "Critical")); s.Escalations != 0 {
		t.Fatalf("quiet incident's repeat escalated")
	}
	if st := h.state("5555"); st.State != StateOpen || st.AlertID != "alert-2" {
		t.Fatalf("new incident state: %+v", st)
	}
}

// An incident raised in severity alerts at once, whether its alert is open or closed and quiet.
func TestReplayRaiseAlertsAtOnce(t *testing.T) {
	h := newReplayHarness(t)
	if s := h.run(utc(10, 2, 51), bump("b1", utc(10, 0, 47), "Major")); s.Escalations != 1 {
		t.Fatalf("Major bump: %d", s.Escalations)
	}
	// Repeat at the same severity while the alert is active: folded.
	if s := h.run(utc(10, 20, 0), bump("b2", utc(10, 15, 0), "Major")); s.Escalations != 0 {
		t.Fatalf("repeat Major while open escalated")
	}
	// Raised to Critical while the Major alert is still active: alerts at once.
	if s := h.run(utc(10, 40, 0), bump("b3", utc(10, 35, 0), "Critical")); s.Escalations != 1 {
		t.Fatalf("raise while open: escalations=%d, want 1", s.Escalations)
	}
	if st := h.state("4242"); st.State != StateOpen || st.AlertID != "alert-2" || st.LastSeverity != "Critical" {
		t.Fatalf("after raise: %+v", st)
	}
	h.closeAlert("alert-2", utc(10, 45, 0))
	// Dropped back to Major inside the quiet window: not a raise, folded.
	if s := h.run(utc(11, 5, 0), bump("b4", utc(11, 0, 0), "Major")); s.Escalations != 0 {
		t.Fatalf("lower escalating severity while quiet escalated")
	}
	// Raised to Critical again while quiet: alerts at once.
	if s := h.run(utc(11, 25, 0), bump("b5", utc(11, 20, 0), "Critical")); s.Escalations != 1 {
		t.Fatalf("raise while quiet: escalations=%d, want 1", s.Escalations)
	}
}

// A bot message that is not a configured reminder still goes through the classifier.
func TestReplayBotNonReminderUsesClassifier(t *testing.T) {
	h := newReplayHarness(t)
	h.run(utc(14, 5, 34), bump("b2", utc(14, 0, 47), "Critical"))
	h.closeAlert("alert-1", utc(14, 12, 42))
	msg := gchat.Message{ID: "e1", Sender: "IncidentBot", Text: "@Alice Critical incident declared: payments failing.", Time: utc(14, 20, 0)}
	if s := h.run(utc(14, 25, 0), msg); s.Escalations != 1 {
		t.Fatalf("non-reminder bot message: escalations=%d, want 1", s.Escalations)
	}
}
