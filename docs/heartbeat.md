# Heartbeat: get told when the poller stops

`gchat-mentions` cannot report its own death. After each good run it can check in with an
outside monitor such as [Healthchecks.io](https://healthchecks.io) or
[Dead Man's Snitch](https://deadmanssnitch.com). When check-ins stop, the monitor alerts you.

1. Create one check for each scheduled job.
2. Put the check-in URLs in a private file (`chmod 600`):

   ```sh
   HEARTBEAT_URGENT_URL=https://hc-ping.com/<uuid>
   HEARTBEAT_DIGEST_URL=https://hc-ping.com/<uuid>
   ```

3. Point `config.yaml` at it:

   ```yaml
   heartbeat:
     env_file: ~/.credentials/gchat-mentions-heartbeat
   ```

An unset URL turns that heartbeat off. The same keys in the environment override the file.

## When a run checks in

- **Urgent** (`--urgent`): every space was read, the classifier answered, every alert was
  delivered, and the alert service accepted an authenticated read. That last check needs
  `reminder_groups.alert_status_path`, `escalation.webhook.check_get` or
  `escalation.webhook.check_post`.
- **Digest** (a run with a notify space): every space was read and any digest was posted.

A run with a problem does not check in, and prints `Heartbeat ...: withheld: <reason>` on
stderr. One bad run stays quiet if the monitor's grace period covers a few intervals.

Trial runs (`--urgent-init`, `--urgent-mode`, `--urgent-test`) never send the urgent check-in.

The heartbeat does not prove that a phone rings. It stops at the alert service.
