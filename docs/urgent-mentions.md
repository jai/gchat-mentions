# Urgent Mentions

`gchat-mentions` can classify new unread mentions and direct messages for actionability and urgency using editable YAML prompts, and trigger optional, rate-limited escalations.

Urgent triage is disabled by default. Basic mention polling works without any classifier keys.

## How it works

1. `gchat-mentions` polls unread mentions (and direct messages when `include_dms` is enabled). Use `active_within` (for example `6h`) so frequent runs only inspect recently active spaces.
2. Each unseen mention newer than `max_age_hours` is queued for classification (up to `max_per_run`, newest first; overflow rolls into `pending.json` for the next run).
3. Recent thread messages are fetched on demand and sent as clean structured JSON `state` (`{space, context, target_message}`) alongside your editable `questions` from `~/.config/gchat-mentions/urgent-prompts.yaml`.
4. Every verdict is appended to `~/.local/state/gchat-mentions/urgent/verdicts.jsonl`, and actionable/urgent summaries are included in `latest.json`.
5. Deterministic code evaluates two independent `noul` scores:
   - **Actionable:** `needs_action >= action_threshold` (default `0.70`)
   - **Urgent escalation:** `(needs_action >= action_threshold && urgent >= urgent_threshold)` **or** `urgent >= urgent_override_threshold` (default `0.85`, for `@all` emergencies where nobody tagged you by name; set `0` to disable).

## Supported classifier providers

Configure one provider, or two or more in shadow mode to compare accuracy, latency, and cost:

- `cloudflare-clef`: Cloudflare Workers AI decision models (`@cf/cloudflare/clef` default, `@cf/cloudflare/clef-flash`, or `@cf/cloudflare/clef-omni`). Prefill-only calibrated probabilities (`output_tokens: 0`) using the native Clef `model` + structured JSON `state` + `questions` schema. `type: cloudflare` with a `@cf/cloudflare/clef*` model also routes here automatically.
- `typesafe`: TypeSafe SystemOne (`model` defaults to `jev-1.14.0`, `api_key_env` defaults to `TYPESAFE_API_KEY`).
- `cloudflare`: Cloudflare Workers AI text-generation models (`model` defaults to `@cf/meta/llama-3.1-8b-instruct-fast`, `account_id_env` defaults to `CLOUDFLARE_ACCOUNT_ID`, `api_key_env` defaults to `CLOUDFLARE_API_TOKEN`).
- `openai-compatible`: Any Chat Completions endpoint (`url`, `model`, and optional `api_key_env` for OpenAI, OpenRouter, LiteLLM, or local Ollama).

Keep API keys out of `config.yaml`. Point each provider's `env_file` to a `chmod 600` `KEY=VALUE` file, or export the environment variables before running.

## Editable prompts file

Generate an editable starter prompts file so you can tune questions without rebuilding the binary:

```sh
gchat-mentions --init-prompts
```

This creates `~/.config/gchat-mentions/urgent-prompts.yaml` (override with `urgent.prompts_file` or `--prompts`, or define inline `urgent.questions` in `config.yaml`). Placeholders `{{user_name}}`, `{{user_context}}`, and `{{recipient}}` are substituted from `config.yaml`.

```yaml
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
```

## Override question

To page on one plain yes/no question, whatever the prompts file decides, add it to the `urgent:` section of `config.yaml`:

```yaml
  override:
    question: "Is this an urgent message addressed to Alex?"
    threshold: 0.90
```

It goes to the classifier in its own request. In a shared request it changes the scores of the other questions.

## Example configuration

Add an `urgent:` section to `~/.config/gchat-mentions/config.yaml`:

```yaml
account: you@company.com
user_name: Your Name
user_id: users/1234567890
gog_env_file: ~/Library/Application Support/gogcli/keyring.env
notify_space: spaces/YOUR_PERSONAL_SPACE
active_within: 168h

urgent:
  enabled: true
  mode: dry-run                 # dry-run (default) | live | auto
  # live_flag_file: ~/.config/gchat-mentions/escalation-live
  timezone: UTC                 # IANA timezone, e.g. Asia/Bangkok
  user_context: "CTO at an early-stage fintech startup"
  prompts_file: ~/.config/gchat-mentions/urgent-prompts.yaml
  include_dms: true
  action_threshold: 0.70
  urgent_threshold: 0.70
  urgent_override_threshold: 0.85
  rule: either                  # either | both | <provider-name>
  max_per_run: 25
  max_age_hours: 6
  quiet_hours:
    start: 22
    end: 7
    hold: true                  # keep urgent messages until 07:00 (default: send, with paging_allowed=false)
  rate_limit:
    min_gap_minutes: 30
    max_per_day: 6
  providers:
    - name: clef
      type: cloudflare-clef
      model: "@cf/cloudflare/clef"
      env_file: ~/.credentials/cloudflare-workers-ai
  escalation:
    webhook:
      env_file: ~/.credentials/urgent-webhook
      url_env: URL
      # url_path: /alerts         # Optional path appended to the resolved base URL
      key_env: KEY
      key_header: Authorization
      key_scheme: Bearer
      # Optional custom JSON payload template (omit to send the default full event object).
      # String placeholders: {{sender}}, {{space}}, {{space_id}}, {{space_type}},
      # {{text}}, {{excerpt}}, {{link}}, {{message_id}}, {{ts_local}}, {{scores}}, {{paging_allowed}}.
      # {{env:NAME}} reads a secret from the environment or env_file. Trial runs leave it unfilled.
      # {{scores}} is the classifier's internal scoring: keep it out of text a person reads
      # (verdicts.jsonl already records it for every mention).
      # payload:
      #   title: "Urgent Chat: {{sender}} ({{space}})"
      #   body: "{{excerpt}}\n{{link}}"
      #   repeat_minutes: 30
      # field_max_runes:
      #   title: 100
      #   body: 500
    command:
      argv:
        - my-readonly-agent
        - --brief-file
        - "{{brief_path}}"
      detach: true
```

## Grouping bot reminders

Some bots repeat the same reminder about one subject, for example an incident bot that posts
"Status bump: <incident> <severity>" every few hours until someone updates the incident.
Without grouping, every repeat is a new message and becomes a new escalation. With
`reminder_groups`, each subject gets one escalation:

```yaml
urgent:
  reminder_groups:
    quiet_after_close_hours: 4    # after the recipient closes the alert, stay quiet this long
    open_max_age_hours: 12        # an alert whose state cannot be read back re-arms after this
    alert_status_path: /persistent-alerts?status=all&limit=50   # GET on the webhook base URL
    rules:
      - name: incident-status-bump
        senders: ["IncidentBot"]  # exact display names; required, so humans are never grouped
        pattern: 'Status bump: (?P<key>\d+)\*?\s+(?P<severity>[A-Za-z]+)\.'
        escalate_severities: [Critical, Major]   # highest first
```

A message is a reminder only when a listed sender posted it and the pattern matches. Its
subject state alone decides whether it escalates; every other message, including a human
reply in the same thread, goes through the classifier as before.

| From | Event | To | Reminder |
| --- | --- | --- | --- |
| no_alert | escalating reminder | open | escalate |
| no_alert | low reminder | cleared | suppress |
| open | escalating reminder | open | suppress |
| open | raised reminder | open | escalate |
| open | low reminder | cleared | suppress |
| open | alert closed (read back) | acked_quiet | — |
| open | alert lost (unreadable past `open_max_age_hours`) | no_alert | — |
| acked_quiet | escalating reminder | acked_quiet | suppress |
| acked_quiet | raised reminder | open | escalate |
| acked_quiet | low reminder | cleared | suppress |
| acked_quiet | quiet window over | no_alert | — |
| cleared | escalating reminder | open | escalate |
| cleared | low reminder | cleared | suppress |

A low reminder has a severity outside `escalate_severities`; a raised reminder ranks above
the subject's previous severity (for example Major to Critical), so it alerts at once. Each
subject is separate: a new incident alerts at once even while another is quiet. A subject only becomes `open`
after the webhook accepted the escalation; a rate-limited or failed escalation leaves it
unchanged. The alert id is the `id` field of the webhook's JSON response (or `webhook.id_field`), and read-back
expects `{"alerts":[{"id","status","closed_at"}]}` where any status other than `active` is
closed. State lives in `reminder_groups.json` in the urgent state directory; each decision
is logged under `escalation.reminder` in `verdicts.jsonl`.

## Page with Grafana OnCall

1. In Grafana OnCall, create a **Formatted webhook** integration with an escalation chain that notifies you.
2. Save its URL in a `chmod 600` file, for example `~/.credentials/grafana-oncall`. The URL is a secret: anyone who has it can page you.

   ```sh
   GRAFANA_ONCALL_URL=https://oncall-prod-.../integrations/v1/formatted_webhook/<token>/
   ```

3. Send alerts to it:

   ```yaml
   urgent:
     quiet_hours: { start: 22, end: 7, hold: true }   # OnCall has no quiet hours of its own
     escalation:
       webhook:
         env_file: ~/.credentials/grafana-oncall
         url_env: GRAFANA_ONCALL_URL
         check_get: true          # each run checks that OnCall still accepts the URL (see heartbeat.md)
         payload:
           alert_uid: "{{message_id}}"
           title: "Urgent Chat: {{sender}} ({{space}})"
           message: "{{excerpt}}"
           link_to_upstream_details: "{{link}}"
           state: alerting
   ```

   Leave out `reminder_groups.alert_status_path`: it reads a different API. Reminder groups then use `open_max_age_hours` only.

## Page with Pushover

1. In [Pushover](https://pushover.net), create an application. Copy its API token and your user key.
2. Save both in a `chmod 600` file, for example `~/.credentials/pushover`:

   ```sh
   PUSHOVER_APP_TOKEN=...
   PUSHOVER_USER_KEY=...
   ```

3. Send alerts to it:

   ```yaml
   urgent:
     quiet_hours: { start: 22, end: 7, hold: true }   # priority 1 and 2 ignore Pushover's quiet hours
     escalation:
       webhook:
         url: https://api.pushover.net/1/messages.json
         env_file: ~/.credentials/pushover
         id_field: receipt        # logged with each page; shows whether you acknowledged it
         check_post:              # each run checks both keys and that a device is active; sends nothing
           url: https://api.pushover.net/1/users/validate.json
           payload: { token: "{{env:PUSHOVER_APP_TOKEN}}", user: "{{env:PUSHOVER_USER_KEY}}" }
         payload:
           token: "{{env:PUSHOVER_APP_TOKEN}}"
           user: "{{env:PUSHOVER_USER_KEY}}"
           title: "Urgent Chat: {{sender}} ({{space}})"
           message: "{{excerpt}}"
           url: "{{link}}"
           url_title: Open in Google Chat
           priority: 2            # repeats until you acknowledge it
           retry: 60              # seconds between repeats, at least 30
           expire: 3600           # stop after this many seconds, at most 10800
         field_max_runes: { title: 250, message: 1024 }
   ```

   Leave out `reminder_groups.alert_status_path`, as with Grafana OnCall.

## Safe rollout workflow

1. Create the editable prompts file and bootstrap seen history so old unread messages are not classified on the first run:

   ```sh
   gchat-mentions --init-prompts
   gchat-mentions --urgent-init --active-within 6h --notify-space none
   ```

2. Test classification and dry-run escalation with a synthetic outage message (never posts or spawns live):

   ```sh
   gchat-mentions --urgent-test
   gchat-mentions --urgent-test --urgent-offline
   ```

3. Run in shadow (`dry-run`) mode on a 5-minute schedule while keeping a 2-hour digest on the same config:

   ```sh
   # 5-minute urgent watcher (no digest post)
   gchat-mentions --urgent --active-within 6h --notify-space none --format compact

   # 2-hour digest (no urgent classification)
   gchat-mentions --no-urgent --format compact
   ```

4. Review `~/.local/state/gchat-mentions/urgent/verdicts.jsonl` and `run.log`. When verdicts match your expectations, switch `mode: live` (or create your `live_flag_file`).
