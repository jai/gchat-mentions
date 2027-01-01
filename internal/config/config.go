// Package config loads and initializes gchat-mentions configuration.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config holds user settings for gchat-mentions.
type Config struct {
	Account            string       `yaml:"account"`
	UserName           string       `yaml:"user_name"`
	UserID             string       `yaml:"user_id,omitempty"`
	GogEnvFile         string       `yaml:"gog_env_file,omitempty"`
	NotifySpace        string       `yaml:"notify_space,omitempty"`
	OutputPath         string       `yaml:"output_path,omitempty"`
	Spaces             []string     `yaml:"spaces,omitempty"`
	ExcludeSpaces      []string     `yaml:"exclude_spaces,omitempty"`
	AnnouncementSpaces []string     `yaml:"announcement_spaces,omitempty"`
	IgnorePrefixes     []string     `yaml:"ignore_prefixes,omitempty"`
	IncludeDMs         bool         `yaml:"include_dms,omitempty"`
	IncludeGroupChats  bool         `yaml:"include_group_chats,omitempty"`
	ActiveWithin       string       `yaml:"active_within,omitempty"`
	Concurrency        int          `yaml:"concurrency,omitempty"`
	Urgent             UrgentConfig `yaml:"urgent,omitempty"`
	// Heartbeat pings an outside monitor after each good run, so a silent stop raises an alarm.
	Heartbeat HeartbeatConfig `yaml:"heartbeat,omitempty"`
	// Sort holds the rules for --sort.
	Sort *SortConfig `yaml:"sort,omitempty"`
}

// SortConfig splits mentions into the ones that need the user, routine reminders and mentions
// (see docs/sort-mentions.md). Senders are exact display names. Patterns are Go regexps.
type SortConfig struct {
	// OwnBots work for the user. Their messages are mentions unless RaisedHand matches.
	OwnBots    []string `yaml:"own_bots,omitempty"`
	RaisedHand string   `yaml:"raised_hand,omitempty"`
	// AskSenders tag the user only when they need something.
	AskSenders []string `yaml:"ask_senders,omitempty"`
	// RoutineSenders and RoutinePatterns mark reminders, whoever posts them.
	RoutineSenders  []string `yaml:"routine_senders,omitempty"`
	RoutinePatterns []string `yaml:"routine_patterns,omitempty"`
	// Empty patterns use the defaults in internal/sorter.
	AskPattern    string `yaml:"ask_pattern,omitempty"`
	PRPattern     string `yaml:"pr_pattern,omitempty"`
	ReviewPattern string `yaml:"review_pattern,omitempty"`
	// Question is one yes/no question for the first decision model in urgent.providers. It is
	// asked only when no rule settles a message. Empty: such a message is a mention.
	Question          string  `yaml:"question,omitempty"`
	QuestionThreshold float64 `yaml:"question_threshold,omitempty"` // default 0.5
}

// OverrideConfig is one plain yes/no question that escalates on its own when its score reaches
// Threshold. An empty Question turns it off.
type OverrideConfig struct {
	Question  string  `yaml:"question,omitempty"`
	Threshold float64 `yaml:"threshold,omitempty"`
}

// HeartbeatConfig locates the check-in URLs of an outside monitor such as Healthchecks.io or
// Dead Man's Snitch. The URLs are secrets, so they live in EnvFile (or the environment) as
// HEARTBEAT_URGENT_URL and HEARTBEAT_DIGEST_URL. An unset URL turns that heartbeat off.
type HeartbeatConfig struct {
	EnvFile string `yaml:"env_file,omitempty"`
}

// QuestionConfig defines one typed Clef/Jev decision question loaded from config or prompts_file.
type QuestionConfig struct {
	Type         string `yaml:"type" json:"type"` // noul | choice | score
	Instructions string `yaml:"instructions" json:"instructions"`
	Criteria     any    `yaml:"criteria,omitempty" json:"criteria,omitempty"`
}

// PromptsFile is the YAML/JSON schema for an external urgent prompts file.
type PromptsFile struct {
	Questions map[string]QuestionConfig `yaml:"questions" json:"questions"`
}

// UrgentConfig configures optional urgency classification and escalation.
type UrgentConfig struct {
	Enabled                 bool                      `yaml:"enabled,omitempty"`
	Mode                    string                    `yaml:"mode,omitempty"`
	LiveFlagFile            string                    `yaml:"live_flag_file,omitempty"`
	Timezone                string                    `yaml:"timezone,omitempty"`
	UserContext             string                    `yaml:"user_context,omitempty"`
	Definition              string                    `yaml:"definition,omitempty"`
	PromptsFile             string                    `yaml:"prompts_file,omitempty"`
	Questions               map[string]QuestionConfig `yaml:"questions,omitempty"`
	IncludeDMs              *bool                     `yaml:"include_dms,omitempty"`
	Threshold               float64                   `yaml:"threshold,omitempty"`
	ActionThreshold         float64                   `yaml:"action_threshold,omitempty"`
	UrgentThreshold         float64                   `yaml:"urgent_threshold,omitempty"`
	UrgentOverrideThreshold *float64                  `yaml:"urgent_override_threshold,omitempty"`
	Override                OverrideConfig            `yaml:"override,omitempty"`
	Rule                    string                    `yaml:"rule,omitempty"`
	MaxPerRun               int                       `yaml:"max_per_run,omitempty"`
	MaxAgeHours             float64                   `yaml:"max_age_hours,omitempty"`
	SeenRetentionDays       int                       `yaml:"seen_retention_days,omitempty"`
	StateDir                string                    `yaml:"state_dir,omitempty"`
	QuietHours              *QuietHoursConfig         `yaml:"quiet_hours,omitempty"`
	RateLimit               RateLimitConfig           `yaml:"rate_limit,omitempty"`
	Providers               []ProviderConfig          `yaml:"providers,omitempty"`
	Escalation              EscalationConfig          `yaml:"escalation,omitempty"`
	ReminderGroups          *ReminderGroupsConfig     `yaml:"reminder_groups,omitempty"`
}

// ReminderGroupsConfig collapses repeated bot reminders about one subject (for example an
// incident's periodic status bump) into a single escalation per subject.
type ReminderGroupsConfig struct {
	// QuietAfterCloseHours suppresses new reminders for a subject this long after its alert
	// was closed (done or cancelled) by the recipient. Default 4.
	QuietAfterCloseHours float64 `yaml:"quiet_after_close_hours,omitempty"`
	// OpenMaxAgeHours bounds how long an open alert suppresses reminders when its state
	// cannot be read back. Default 12.
	OpenMaxAgeHours float64 `yaml:"open_max_age_hours,omitempty"`
	// AlertStatusPath is a GET path on the webhook's base URL (same credentials) returning
	// {"alerts":[{"id","status","closed_at"}]}. Empty disables read-back.
	AlertStatusPath string `yaml:"alert_status_path,omitempty"`
	// Rules match reminder messages. A message matches when its sender is listed and the
	// pattern matches its text.
	Rules []ReminderRuleConfig `yaml:"rules,omitempty"`
}

// ReminderRuleConfig describes one bot reminder shape.
type ReminderRuleConfig struct {
	Name string `yaml:"name"`
	// Senders are exact display names of the bots that post this reminder. Required, so
	// human messages that quote a reminder are never grouped.
	Senders []string `yaml:"senders"`
	// Pattern is a Go regexp with a named group "key" (the subject, e.g. an incident number)
	// and an optional named group "severity".
	Pattern string `yaml:"pattern"`
	// EscalateSeverities lists severities (case-insensitive) that escalate, highest first. A
	// matched reminder with any other severity clears the subject; one that ranks above the
	// subject's previous severity alerts even while the subject is open or quiet. Empty: every
	// match escalates.
	EscalateSeverities []string `yaml:"escalate_severities,omitempty"`
}

// QuietHoursConfig defines local hours [Start, End) where paging is disallowed.
// Wrap-around windows such as Start: 22, End: 7 are supported.
type QuietHoursConfig struct {
	Start int `yaml:"start"`
	End   int `yaml:"end"`
	// Hold keeps an urgent message until End instead of sending it during quiet hours. Use it
	// when the alert service has no quiet hours of its own.
	Hold bool `yaml:"hold,omitempty"`
}

// RateLimitConfig bounds escalation frequency.
type RateLimitConfig struct {
	MinGapMinutes float64 `yaml:"min_gap_minutes,omitempty"`
	MaxPerDay     int     `yaml:"max_per_day,omitempty"`
}

// ProviderConfig defines one urgency classifier backend.
type ProviderConfig struct {
	Name           string `yaml:"name"`
	Type           string `yaml:"type"` // cloudflare-clef | typesafe | cloudflare | openai-compatible
	Model          string `yaml:"model,omitempty"`
	URL            string `yaml:"url,omitempty"`
	APIKeyEnv      string `yaml:"api_key_env,omitempty"`
	AccountIDEnv   string `yaml:"account_id_env,omitempty"`
	EnvFile        string `yaml:"env_file,omitempty"`
	TimeoutSeconds int    `yaml:"timeout_seconds,omitempty"`
}

// EscalationConfig configures optional webhook and fallback command dispatch.
type EscalationConfig struct {
	Webhook *WebhookConfig `yaml:"webhook,omitempty"`
	Command *CommandConfig `yaml:"command,omitempty"`
}

// WebhookConfig configures an HTTP JSON escalation webhook.
type WebhookConfig struct {
	URL            string `yaml:"url,omitempty"`
	URLEnv         string `yaml:"url_env,omitempty"`
	URLPath        string `yaml:"url_path,omitempty"`
	KeyEnv         string `yaml:"key_env,omitempty"`
	KeyHeader      string `yaml:"key_header,omitempty"`
	KeyScheme      string `yaml:"key_scheme,omitempty"`
	EnvFile        string `yaml:"env_file,omitempty"`
	TimeoutSeconds int    `yaml:"timeout_seconds,omitempty"`
	// CheckGet sends a GET to the webhook URL on each live run. A non-2xx reply withholds the
	// heartbeat. Use it only when a GET does not create an alert.
	CheckGet bool `yaml:"check_get,omitempty"`
	// CheckPost does the same with a POST to another URL, for services that have a validation endpoint.
	CheckPost *WebhookCheckConfig `yaml:"check_post,omitempty"`
	// Payload strings can hold "{{env:NAME}}", read from the environment or EnvFile.
	Payload       map[string]any `yaml:"payload,omitempty"`
	FieldMaxRunes map[string]int `yaml:"field_max_runes,omitempty"`
	// IDField names the field of the webhook's JSON response that identifies the alert. Default "id".
	IDField string `yaml:"id_field,omitempty"`
}

// WebhookCheckConfig is a JSON POST that proves the credentials work without creating an alert.
type WebhookCheckConfig struct {
	URL     string         `yaml:"url"`
	Payload map[string]any `yaml:"payload,omitempty"`
}

// CommandConfig configures an optional fallback command (e.g. a read-only agent).
// Tokens "{{brief}}" and "{{brief_path}}" in Argv are substituted before running.
type CommandConfig struct {
	Argv           []string `yaml:"argv,omitempty"`
	EnvFile        string   `yaml:"env_file,omitempty"`
	TimeoutSeconds int      `yaml:"timeout_seconds,omitempty"`
	Detach         bool     `yaml:"detach,omitempty"`
}

// ExpandHome replaces a leading "~/" with the user's home directory.
func ExpandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}

// DefaultConfigPath returns $XDG_CONFIG_HOME/gchat-mentions/config.yaml or ~/.config/gchat-mentions/config.yaml.
func DefaultConfigPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "gchat-mentions", "config.yaml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "gchat-mentions", "config.yaml"), nil
}

// DefaultPromptsPath returns $XDG_CONFIG_HOME/gchat-mentions/urgent-prompts.yaml or ~/.config/gchat-mentions/urgent-prompts.yaml.
func DefaultPromptsPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "gchat-mentions", "urgent-prompts.yaml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "gchat-mentions", "urgent-prompts.yaml"), nil
}

// DefaultOutputPath returns $XDG_STATE_HOME/gchat-mentions/latest.json or ~/.local/state/gchat-mentions/latest.json.
func DefaultOutputPath() (string, error) {
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
		return filepath.Join(xdg, "gchat-mentions", "latest.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", "gchat-mentions", "latest.json"), nil
}

// DefaultUrgentStateDir returns $XDG_STATE_HOME/gchat-mentions/urgent or ~/.local/state/gchat-mentions/urgent.
func DefaultUrgentStateDir() (string, error) {
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
		return filepath.Join(xdg, "gchat-mentions", "urgent"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", "gchat-mentions", "urgent"), nil
}

// LoadPromptsFile reads an external YAML/JSON urgent prompts file.
// If explicit is false and the default file does not exist, returns (nil, nil).
func LoadPromptsFile(path string, explicit bool) (map[string]QuestionConfig, error) {
	if strings.TrimSpace(path) == "" {
		var err error
		path, err = DefaultPromptsPath()
		if err != nil {
			return nil, err
		}
	} else {
		var err error
		path, err = ExpandHome(strings.TrimSpace(path))
		if err != nil {
			return nil, err
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if !explicit && errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read prompts file %s: %w", path, err)
	}

	var pf PromptsFile
	if err := yaml.Unmarshal(data, &pf); err != nil {
		return nil, fmt.Errorf("parse prompts file %s: %w", path, err)
	}
	if len(pf.Questions) == 0 {
		return nil, fmt.Errorf("prompts file %s defines no questions", path)
	}
	return pf.Questions, nil
}

// ReadEnvFile parses a simple KEY=VALUE file (supporting optional "export " prefix and quotes).
// Missing files return an empty map and nil error. Secret values are never logged.
func ReadEnvFile(path string) (map[string]string, error) {
	out := make(map[string]string)
	if strings.TrimSpace(path) == "" {
		return out, nil
	}
	expanded, err := ExpandHome(strings.TrimSpace(path))
	if err != nil {
		return nil, err
	}
	f, err := os.Open(expanded)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return nil, fmt.Errorf("read env file %s: %w", expanded, err)
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if key != "" {
			out[key] = val
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan env file %s: %w", expanded, err)
	}
	return out, nil
}

// Load reads a YAML config file. If path is empty, it checks DefaultConfigPath
// and returns an empty Config (no error) when the default file does not exist.
func Load(path string) (*Config, error) {
	explicit := path != ""
	if !explicit {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	} else {
		var err error
		path, err = ExpandHome(path)
		if err != nil {
			return nil, err
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if !explicit && errors.Is(err, os.ErrNotExist) {
			return &Config{}, nil
		}
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	return &cfg, nil
}

const starterConfigTemplate = `# gchat-mentions configuration
# Google Workspace account authorized in gog (run: gog auth list)
account: you@company.com

# Your Google Chat display name for mention matching
user_name: Your Name

# Optional: Google Chat user ID (e.g. users/1234567890)
# user_id: ""

# Optional: KEY=VALUE env file loaded for headless gog runs (e.g. keyring password)
# gog_env_file: ~/Library/Application Support/gogcli/keyring.env

# Optional: Google Chat space ID to post unread mention digests to (leave empty to skip posting)
# notify_space: spaces/YOUR_SPACE_ID

# Optional: Where to write the latest JSON report (defaults to ~/.local/state/gchat-mentions/latest.json)
# output_path: ""

# Optional: Only scan spaces active within this duration (e.g. 168h for 7 days, 6h for urgent polling)
# active_within: ""

# Optional: Include direct messages or group chats when polling
# include_dms: false
# include_group_chats: false

# Optional: Only scan spaces whose name contains one of these substrings (empty = all spaces)
# spaces: []

# Optional: Skip spaces whose name contains any of these substrings
exclude_spaces:
  - TEST

# Optional: Suppress @all-only mentions in noisy announcement spaces (direct mentions still come through)
announcement_spaces: []

# Optional: Ignore automated messages starting with any of these prefixes
ignore_prefixes: []

# Optional: Check in with an outside monitor after each good run (see docs/heartbeat.md)
# heartbeat:
#   env_file: ~/.credentials/gchat-mentions-heartbeat

# Optional: Rules for --sort, which splits mentions into needs you, routine and mentions
# (see docs/sort-mentions.md)
# sort:
#   routine_senders: ["ReviewBot"]

# Optional: Classify new mentions for actionability and urgency.
# Run 'gchat-mentions --init-prompts' to create ~/.config/gchat-mentions/urgent-prompts.yaml.
# See docs/urgent-mentions.md for full configuration.
# urgent:
#   enabled: false
#   mode: dry-run
#   timezone: UTC
#   user_context: "Engineering Lead"
#   prompts_file: ~/.config/gchat-mentions/urgent-prompts.yaml
#   action_threshold: 0.70
#   urgent_threshold: 0.70
#   urgent_override_threshold: 0.85
#   rule: either
#   providers: []
`

const starterPromptsTemplate = `# Classifier questions for gchat-mentions urgent triage (Clef / Jev schema).
# Edit this file freely — changes apply on the next run without rebuilding.
# Placeholders {{user_name}} and {{user_context}} are substituted from config.yaml.
questions:
  needs_action:
    type: noul
    instructions: >-
      From the Google Chat messages provided, does target_message indicate that
      {{recipient}} needs to personally act, approve, decide, or reply?
    criteria:
      "true": >-
        Target message asks or expects {{user_name}} personally to act, approve,
        decide, unblock, or reply, and is not already resolved in context.
      "false": >-
        Informational update, status notice, automated digest, broadcast announcement,
        addressed to someone else, or already resolved in context.
  urgent:
    type: noul
    instructions: >-
      Does target_message require {{recipient}} to respond immediately (worth
      interrupting a meeting or focus block right now)?
    criteria:
      "true": >-
        Needs {{user_name}}'s immediate attention right now, worth interrupting
        a meeting: active production outage or customer-facing incident, live
        security or fraud emergency, or a hard same-hour deadline where waiting
        causes immediate harm.
      "false": >-
        Can wait a few hours or until a scheduled meeting later today: routine
        PR reviews or CI overrides, IT access requests, roadmap or migration
        timelines days or weeks away, status updates, or async decisions.
`

// WriteStarter atomically creates a starter config file if it does not already exist.
// Returns true if the file was created, false if it already existed.
func WriteStarter(path string) (bool, error) {
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return false, err
		}
	} else {
		var err error
		path, err = ExpandHome(path)
		if err != nil {
			return false, err
		}
	}
	return writeFileIfAbsent(path, starterConfigTemplate)
}

// WriteStarterPrompts creates a starter urgent-prompts.yaml file if it does not exist.
// Returns true if created, false if it already existed.
func WriteStarterPrompts(path string) (bool, error) {
	if path == "" {
		var err error
		path, err = DefaultPromptsPath()
		if err != nil {
			return false, err
		}
	} else {
		var err error
		path, err = ExpandHome(path)
		if err != nil {
			return false, err
		}
	}
	return writeFileIfAbsent(path, starterPromptsTemplate)
}

func writeFileIfAbsent(path, content string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, fmt.Errorf("create directory: %w", err)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("close %s: %w", path, err)
	}
	return true, nil
}
