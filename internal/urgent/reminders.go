package urgent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
	"github.com/jai/gchat-mentions/internal/gchat"
)

// Reminder grouping collapses a bot's repeated reminders about one subject (for example an
// incident's periodic "status bump") into one escalation per subject. Each subject is a
// small state machine; every change goes through NextGroupState and its transition table.

// Defaults for reminder grouping windows.
const (
	DefaultQuietAfterCloseHours = 4
	DefaultOpenMaxAgeHours      = 12
	reminderRetention           = 14 * 24 * time.Hour
	reminderStateFile           = "reminder_groups.json"
)

// GroupState is the escalation state of one reminder subject.
type GroupState string

// Group states.
const (
	// StateNoAlert: no alert is outstanding; the next escalating reminder escalates.
	StateNoAlert GroupState = "no_alert"
	// StateOpen: an alert was delivered and has not been seen closed; reminders are suppressed.
	StateOpen GroupState = "open"
	// StateAckedQuiet: the recipient closed the alert; reminders are suppressed until the quiet window ends.
	StateAckedQuiet GroupState = "acked_quiet"
	// StateCleared: the subject's latest reminder was below the escalating severities.
	StateCleared GroupState = "cleared"
)

// GroupEvent is something that happened to a reminder subject.
type GroupEvent string

// Group events.
const (
	// EventEscalatingReminder: a reminder arrived with an escalating severity (or the rule has none).
	EventEscalatingReminder GroupEvent = "escalating_reminder"
	// EventRaisedReminder: an escalating reminder whose severity ranks above the subject's last one.
	EventRaisedReminder GroupEvent = "raised_reminder"
	// EventLowReminder: a reminder arrived with a severity outside the escalating set.
	EventLowReminder GroupEvent = "low_reminder"
	// EventAlertClosed: read-back shows the outstanding alert was closed.
	EventAlertClosed GroupEvent = "alert_closed"
	// EventAlertLost: the open alert could not be confirmed active within the open window.
	EventAlertLost GroupEvent = "alert_lost"
	// EventQuietElapsed: the quiet window after a close has ended.
	EventQuietElapsed GroupEvent = "quiet_elapsed"
)

// GroupAction is what the runner does with the reminder that caused a transition.
type GroupAction string

// Group actions.
const (
	// ActionEscalate: escalate the reminder; the new state holds only if delivery succeeds.
	ActionEscalate GroupAction = "escalate"
	// ActionSuppress: record the reminder without escalating.
	ActionSuppress GroupAction = "suppress"
	// ActionNone: a bookkeeping transition with no reminder attached.
	ActionNone GroupAction = "none"
)

type groupTransition struct {
	to     GroupState
	action GroupAction
}

// GroupStates and GroupEvents list every state and event, for exhaustive checks.
var (
	GroupStates = []GroupState{StateNoAlert, StateOpen, StateAckedQuiet, StateCleared}
	GroupEvents = []GroupEvent{EventEscalatingReminder, EventRaisedReminder, EventLowReminder, EventAlertClosed, EventAlertLost, EventQuietElapsed}
)

// groupTransitions is the complete transition table. A (state, event) pair that is absent is
// an invalid transition and NextGroupState rejects it.
//
//	from         | event               | to          | action
//	-------------+---------------------+-------------+---------
//	no_alert     | escalating_reminder | open        | escalate
//	no_alert     | low_reminder        | cleared     | suppress
//	open         | escalating_reminder | open        | suppress
//	open         | raised_reminder     | open        | escalate
//	open         | low_reminder        | cleared     | suppress
//	open         | alert_closed        | acked_quiet | none
//	open         | alert_lost          | no_alert    | none
//	acked_quiet  | escalating_reminder | acked_quiet | suppress
//	acked_quiet  | raised_reminder     | open        | escalate
//	acked_quiet  | low_reminder        | cleared     | suppress
//	acked_quiet  | quiet_elapsed       | no_alert    | none
//	cleared      | escalating_reminder | open        | escalate
//	cleared      | low_reminder        | cleared     | suppress
var groupTransitions = map[GroupState]map[GroupEvent]groupTransition{
	StateNoAlert: {
		EventEscalatingReminder: {StateOpen, ActionEscalate},
		EventLowReminder:        {StateCleared, ActionSuppress},
	},
	StateOpen: {
		EventEscalatingReminder: {StateOpen, ActionSuppress},
		EventRaisedReminder:     {StateOpen, ActionEscalate},
		EventLowReminder:        {StateCleared, ActionSuppress},
		EventAlertClosed:        {StateAckedQuiet, ActionNone},
		EventAlertLost:          {StateNoAlert, ActionNone},
	},
	StateAckedQuiet: {
		EventEscalatingReminder: {StateAckedQuiet, ActionSuppress},
		EventRaisedReminder:     {StateOpen, ActionEscalate},
		EventLowReminder:        {StateCleared, ActionSuppress},
		EventQuietElapsed:       {StateNoAlert, ActionNone},
	},
	StateCleared: {
		EventEscalatingReminder: {StateOpen, ActionEscalate},
		EventLowReminder:        {StateCleared, ActionSuppress},
	},
}

// NextGroupState applies event to state using the transition table.
func NextGroupState(state GroupState, event GroupEvent) (GroupState, GroupAction, error) {
	row, ok := groupTransitions[state]
	if !ok {
		return state, ActionNone, fmt.Errorf("reminder group: unknown state %q", state)
	}
	tr, ok := row[event]
	if !ok {
		return state, ActionNone, fmt.Errorf("reminder group: invalid transition %s --%s-->", state, event)
	}
	return tr.to, tr.action, nil
}

// ReminderSettings is the resolved reminder_groups configuration.
type ReminderSettings struct {
	QuietAfterClose time.Duration
	OpenMaxAge      time.Duration
	AlertStatusPath string
	Rules           []ReminderRule
}

// ReminderRule is one compiled reminder shape.
type ReminderRule struct {
	Name    string
	Senders map[string]bool
	Pattern *regexp.Regexp
	// EscalateSeverities maps a lower-cased severity to its rank; 0 is the highest.
	EscalateSeverities map[string]int
}

// severityRank returns the rank of severity in rule (0 highest), or -1 when it does not escalate.
func (r ReminderRule) severityRank(severity string) int {
	if rank, ok := r.EscalateSeverities[strings.ToLower(strings.TrimSpace(severity))]; ok {
		return rank
	}
	return -1
}

func resolveReminderSettings(cfg *config.ReminderGroupsConfig) (*ReminderSettings, error) {
	if cfg == nil || len(cfg.Rules) == 0 {
		return nil, nil
	}
	quiet := cfg.QuietAfterCloseHours
	if quiet <= 0 {
		quiet = DefaultQuietAfterCloseHours
	}
	openMax := cfg.OpenMaxAgeHours
	if openMax <= 0 {
		openMax = DefaultOpenMaxAgeHours
	}
	out := &ReminderSettings{
		QuietAfterClose: time.Duration(quiet * float64(time.Hour)),
		OpenMaxAge:      time.Duration(openMax * float64(time.Hour)),
		AlertStatusPath: strings.TrimSpace(cfg.AlertStatusPath),
	}
	names := map[string]bool{}
	for i, rc := range cfg.Rules {
		name := strings.TrimSpace(rc.Name)
		if name == "" {
			return nil, fmt.Errorf("reminder_groups.rules[%d]: name is required", i)
		}
		if names[name] {
			return nil, fmt.Errorf("reminder_groups.rules[%d]: duplicate name %q", i, name)
		}
		names[name] = true
		senders := map[string]bool{}
		for _, s := range rc.Senders {
			if s = strings.TrimSpace(s); s != "" {
				senders[s] = true
			}
		}
		if len(senders) == 0 {
			return nil, fmt.Errorf("reminder_groups.rules[%d] %q: senders is required", i, name)
		}
		re, err := regexp.Compile(rc.Pattern)
		if err != nil {
			return nil, fmt.Errorf("reminder_groups.rules[%d] %q: pattern: %w", i, name, err)
		}
		if re.SubexpIndex("key") < 0 {
			return nil, fmt.Errorf("reminder_groups.rules[%d] %q: pattern needs a named group (?P<key>...)", i, name)
		}
		sev := map[string]int{}
		for _, s := range rc.EscalateSeverities {
			if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
				if _, dup := sev[s]; !dup {
					sev[s] = len(sev)
				}
			}
		}
		out.Rules = append(out.Rules, ReminderRule{Name: name, Senders: senders, Pattern: re, EscalateSeverities: sev})
	}
	return out, nil
}

// ReminderMatch is a message recognised as a bot reminder.
type ReminderMatch struct {
	Rule     string
	Key      string // state key: rule, space and subject
	Subject  string
	Severity string
	Event    GroupEvent
}

// MatchReminder reports whether msg is a configured bot reminder and which event it raises.
func (rs *ReminderSettings) MatchReminder(msg gchat.Message) (ReminderMatch, bool) {
	if rs == nil {
		return ReminderMatch{}, false
	}
	for _, r := range rs.Rules {
		if !r.Senders[strings.TrimSpace(msg.Sender)] {
			continue
		}
		m := r.Pattern.FindStringSubmatch(msg.Text)
		if m == nil {
			continue
		}
		subject := strings.TrimSpace(m[r.Pattern.SubexpIndex("key")])
		if subject == "" {
			continue
		}
		severity := ""
		if idx := r.Pattern.SubexpIndex("severity"); idx >= 0 {
			severity = strings.TrimSpace(m[idx])
		}
		event := EventEscalatingReminder
		if len(r.EscalateSeverities) > 0 && r.severityRank(severity) < 0 {
			event = EventLowReminder
		}
		return ReminderMatch{
			Rule:     r.Name,
			Key:      r.Name + "|" + msg.SpaceID + "|" + subject,
			Subject:  subject,
			Severity: severity,
			Event:    event,
		}, true
	}
	return ReminderMatch{}, false
}

// ReminderGroupRecord is the persisted state of one reminder subject.
type ReminderGroupRecord struct {
	State         GroupState `json:"state"`
	AlertID       string     `json:"alert_id,omitempty"`
	OpenedAt      time.Time  `json:"opened_at,omitzero"`
	ClosedAt      time.Time  `json:"closed_at,omitzero"`
	LastMessageID string     `json:"last_message_id,omitempty"`
	LastMessageAt time.Time  `json:"last_message_at,omitzero"`
	LastSeverity  string     `json:"last_severity,omitempty"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// ReminderDecision is logged on the verdict record of a matched reminder.
type ReminderDecision struct {
	Rule     string       `json:"rule"`
	Subject  string       `json:"subject"`
	Severity string       `json:"severity,omitempty"`
	From     GroupState   `json:"from"`
	Steps    []GroupEvent `json:"steps"`
	To       GroupState   `json:"to"`
	Action   GroupAction  `json:"action"`
	Note     string       `json:"note,omitempty"`
}

// AlertStatus is an alert's state as read back from the alert service.
type AlertStatus struct {
	Found    bool
	Active   bool
	ClosedAt time.Time
}

// AlertStatusFunc reads one alert's status. An error means the status is unknown.
type AlertStatusFunc func(ctx context.Context, alertID string) (AlertStatus, error)

// PlanReminder decides what to do with a matched reminder at now. It first applies
// bookkeeping events (alert closed or lost, quiet window over), then the reminder's own
// event. The returned record is the state to persist if the action is carried out; for
// ActionEscalate the caller persists it only after a delivered escalation.
func (rs *ReminderSettings) PlanReminder(
	ctx context.Context,
	rec ReminderGroupRecord,
	match ReminderMatch,
	msg gchat.Message,
	now time.Time,
	status AlertStatusFunc,
) (ReminderGroupRecord, ReminderDecision, error) {
	if rec.State == "" {
		rec.State = StateNoAlert
	}
	dec := ReminderDecision{Rule: match.Rule, Subject: match.Subject, Severity: match.Severity, From: rec.State, Steps: []GroupEvent{}}

	apply := func(ev GroupEvent) (GroupAction, error) {
		to, action, err := NextGroupState(rec.State, ev)
		if err != nil {
			return ActionNone, err
		}
		rec.State = to
		dec.Steps = append(dec.Steps, ev)
		return action, nil
	}

	// Out-of-order or repeated delivery of an older reminder never changes state.
	if !rec.LastMessageAt.IsZero() && !msg.Time.IsZero() && !msg.Time.After(rec.LastMessageAt) {
		dec.To, dec.Action, dec.Note = rec.State, ActionSuppress, "older than last reminder"
		return rec, dec, nil
	}

	if rec.State == StateOpen {
		st := AlertStatus{}
		var stErr error
		if status != nil && rec.AlertID != "" {
			st, stErr = status(ctx, rec.AlertID)
		} else {
			stErr = fmt.Errorf("no read-back")
		}
		switch {
		case stErr == nil && st.Found && !st.Active:
			if _, err := apply(EventAlertClosed); err != nil {
				return rec, dec, err
			}
			rec.ClosedAt = st.ClosedAt
			if rec.ClosedAt.IsZero() {
				rec.ClosedAt = now
			}
		case stErr == nil && st.Found && st.Active:
			// Still paging the recipient: stay open.
		default:
			if now.Sub(rec.OpenedAt) >= rs.OpenMaxAge {
				if _, err := apply(EventAlertLost); err != nil {
					return rec, dec, err
				}
			} else if stErr != nil {
				dec.Note = "alert status unknown: " + TruncateRunes(stErr.Error(), 120)
			} else {
				dec.Note = "alert not found in read-back"
			}
		}
	}

	if rec.State == StateAckedQuiet && !now.Before(rec.ClosedAt.Add(rs.QuietAfterClose)) {
		if _, err := apply(EventQuietElapsed); err != nil {
			return rec, dec, err
		}
	}

	event := match.Event
	if event == EventEscalatingReminder && (rec.State == StateOpen || rec.State == StateAckedQuiet) && rs.isRaise(match, rec.LastSeverity) {
		event = EventRaisedReminder
	}
	action, err := apply(event)
	if err != nil {
		return rec, dec, err
	}
	rec.LastMessageID = msg.ID
	rec.LastMessageAt = msg.Time
	rec.LastSeverity = match.Severity
	rec.UpdatedAt = now
	if action == ActionEscalate {
		rec.OpenedAt = now
		rec.ClosedAt = time.Time{}
		rec.AlertID = ""
	}
	if rec.State == StateCleared || rec.State == StateNoAlert {
		rec.AlertID = ""
	}
	dec.To, dec.Action = rec.State, action
	return rec, dec, nil
}

// isRaise reports whether match's severity ranks strictly above previous under its rule.
func (rs *ReminderSettings) isRaise(match ReminderMatch, previous string) bool {
	for _, r := range rs.Rules {
		if r.Name != match.Rule {
			continue
		}
		now, before := r.severityRank(match.Severity), r.severityRank(previous)
		return now >= 0 && before >= 0 && now < before
	}
	return false
}

// reminderStore is the on-disk map of subject key to record.
type reminderStore map[string]ReminderGroupRecord

func reminderStorePath(stateDir string) string {
	return filepath.Join(stateDir, reminderStateFile)
}

func loadReminderStore(stateDir string, now time.Time) reminderStore {
	store := reminderStore{}
	readJSONFile(reminderStorePath(stateDir), &store)
	for k, r := range store {
		if (r.State == StateNoAlert || r.State == StateCleared) && now.Sub(r.UpdatedAt) > reminderRetention {
			delete(store, k)
		}
	}
	return store
}

// webhookAlertStatus returns an AlertStatusFunc that lists alerts from the webhook service.
// The response must be {"alerts":[{"id":..,"status":..,"closed_at":..}]}; status "active"
// is open and any other status is closed. It returns nil when read-back is not configured.
func webhookAlertStatus(settings *Settings, client HTTPDoer) AlertStatusFunc {
	if !canReadAlerts(settings) {
		return nil
	}
	return func(ctx context.Context, alertID string) (AlertStatus, error) {
		raw, err := readAlerts(ctx, settings, client)
		if err != nil {
			return AlertStatus{}, err
		}
		return parseAlertStatus(raw, alertID)
	}
}

// checkEscalation proves that the escalation service is up and accepts our credentials,
// without paging anyone. It returns nil when no check is configured.
func checkEscalation(ctx context.Context, settings *Settings, client HTTPDoer, retryDelay time.Duration) error {
	if canReadAlerts(settings) {
		_, err := readAlerts(ctx, settings, client)
		return err
	}
	wh := settings.Escalation.Webhook
	if wh != nil && wh.CheckPost != nil {
		return checkPost(ctx, wh, client, retryDelay)
	}
	if wh == nil || !wh.CheckGet {
		return nil
	}
	target, key, err := resolveWebhookCreds(wh)
	if err != nil {
		return err
	}
	if target == "" {
		return fmt.Errorf("no webhook url")
	}
	_, err = getWebhook(ctx, wh, target, key, client)
	return err
}

func checkPost(ctx context.Context, wh *config.WebhookConfig, client HTTPDoer, retryDelay time.Duration) error {
	secrets, err := payloadSecrets(wh.CheckPost.Payload, wh.EnvFile)
	if err != nil {
		return err
	}
	timeout := DefaultHTTPTimeout
	if wh.TimeoutSeconds > 0 {
		timeout = time.Duration(wh.TimeoutSeconds) * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	payload := renderWebhookValue(wh.CheckPost.Payload, newPlaceholderReplacer(secrets))
	if _, _, err := postJSON(reqCtx, client, wh.CheckPost.URL, nil, payload, retryDelay); err != nil {
		return redact(err, secrets)
	}
	return nil
}

func canReadAlerts(settings *Settings) bool {
	return settings.Reminders != nil && settings.Reminders.AlertStatusPath != "" && settings.Escalation.Webhook != nil
}

func readAlerts(ctx context.Context, settings *Settings, client HTTPDoer) ([]byte, error) {
	wh := settings.Escalation.Webhook
	base, key, err := resolveWebhookBase(wh)
	if err != nil {
		return nil, err
	}
	if base == "" {
		return nil, fmt.Errorf("no webhook base url")
	}
	target, err := url.Parse(strings.TrimRight(base, "/") + "/" + strings.TrimLeft(settings.Reminders.AlertStatusPath, "/"))
	if err != nil {
		return nil, fmt.Errorf("status url: %w", err)
	}
	return getWebhook(ctx, wh, target.String(), key, client)
}

func getWebhook(ctx context.Context, wh *config.WebhookConfig, target, key string, client HTTPDoer) ([]byte, error) {
	timeout := DefaultHTTPTimeout
	if wh.TimeoutSeconds > 0 {
		timeout = time.Duration(wh.TimeoutSeconds) * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid webhook url")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gchat-mentions/urgent")
	for k, v := range webhookAuthHeaders(wh, key) {
		req.Header.Set(k, v)
	}
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, networkError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read: %v", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return raw, nil
}

func parseAlertStatus(raw []byte, alertID string) (AlertStatus, error) {
	var body struct {
		Alerts []struct {
			ID       string `json:"id"`
			Status   string `json:"status"`
			ClosedAt string `json:"closed_at"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return AlertStatus{}, fmt.Errorf("decode alerts: %w", err)
	}
	for _, a := range body.Alerts {
		if a.ID != alertID {
			continue
		}
		st := AlertStatus{Found: true, Active: strings.EqualFold(a.Status, "active")}
		if !st.Active && a.ClosedAt != "" {
			if t, err := time.Parse(time.RFC3339Nano, a.ClosedAt); err == nil {
				st.ClosedAt = t.UTC()
			}
		}
		return st, nil
	}
	return AlertStatus{}, nil
}
