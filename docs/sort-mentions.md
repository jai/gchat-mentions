# Sort mentions

`--sort` splits unread mentions into three groups, so that you can start with the ones that need you:

| Group | What is in it |
| --- | --- |
| Needs you | Someone asks you to do, decide or answer something |
| Routine | Reminders that repeat: pull requests to review, ticket checks |
| Mentions | Thanks, cc, news, and your own bots at work |

The digest and the `compact` and `text` output show the groups in that order. In the JSON report, each mention has a `group` and the `group_rule` that decided it.

Sorting is separate from [urgent triage](urgent-mentions.md). It never sends an alert, and it does not change which messages do.

## Rules

The first rule that fits decides:

1. **Your own bot** (`own_bots`): a mention, unless it raises its hand (`raised_hand`).
2. **A routine sender or text** (`routine_senders`, `routine_patterns`): routine.
3. **A sender that tags you only to ask** (`ask_senders`): needs you.
4. **`@all`, `@here` or cc**: a mention.
5. **A pull request to review**: routine.
6. **A question or a request to you**: needs you.
7. **Anything else**: `question`, if you set one, goes to a decision model. Yes means that the message needs you. Without a question, it is a mention.

Rules 5 and 6 read only what is said to you: from the sentence that tags you, up to a sentence that opens with someone else's tag. In a direct message without a tag, that is the whole message.

A message that needs you becomes a mention once you write later in the same thread, or in the same direct message.

When the model does not answer, the message goes to **Needs you**, and the run prints a warning.

## Set it up

1. Add the rules to `~/.config/gchat-mentions/config.yaml`. Senders are exact display names, and patterns are [Go regular expressions](https://pkg.go.dev/regexp/syntax):

   ```yaml
   sort:
     own_bots: ["MyAssistant"]
     raised_hand: '(?m)^\s*🙋'
     ask_senders: ["IT Help Bot"]
     routine_senders: ["ReviewBot", "GitHub"]
     routine_patterns: ['(?i)stale ticket check']
     question: "Does this message ask Alex to do, decide or answer something?"
     question_threshold: 0.5       # default
   ```

   `question` uses the first `cloudflare-clef` or `typesafe` provider in `urgent.providers`. Each run asks it again for each unread message that no rule settles.

2. Check the result without posting it:

   ```sh
   gchat-mentions --sort --no-urgent --notify-space none --out none --format compact
   ```

3. Add `--sort` to the scheduled digest.

The words that count as a request are English. To change them, set `ask_pattern`. `pr_pattern` and `review_pattern` find pull requests to review. The defaults are in [`internal/sorter/sorter.go`](../internal/sorter/sorter.go).
