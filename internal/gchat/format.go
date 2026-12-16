package gchat

import (
	"fmt"
	"strings"
)

func displaySpaceName(sm SpaceMentions) string {
	if strings.TrimSpace(sm.SpaceName) != "" {
		return sm.SpaceName
	}
	if sm.SpaceType == "DIRECT_MESSAGE" {
		return "Direct message"
	}
	if sm.SpaceType == "GROUP_CHAT" {
		return "Group chat"
	}
	return sm.SpaceID
}

// mentionSection is the subset of a Report's mentions of one kind (direct or
// broadcast), keeping the report's space ordering.
type mentionSection struct {
	Spaces []SpaceMentions
	Total  int
}

// splitMentions separates direct mentions (by user ID, display name, or DM)
// from @all/@here-only broadcasts, using Message.Broadcast.
func splitMentions(report *Report) (direct, broadcast mentionSection) {
	if report == nil {
		return
	}
	for _, sm := range report.Spaces {
		d, b := sm, sm
		d.Mentions, b.Mentions = nil, nil
		for _, m := range sm.Mentions {
			if m.Broadcast {
				b.Mentions = append(b.Mentions, m)
			} else {
				d.Mentions = append(d.Mentions, m)
			}
		}
		if len(d.Mentions) > 0 {
			direct.Spaces = append(direct.Spaces, d)
			direct.Total += len(d.Mentions)
		}
		if len(b.Mentions) > 0 {
			broadcast.Spaces = append(broadcast.Spaces, b)
			broadcast.Total += len(b.Mentions)
		}
	}
	return
}

const (
	directTitle    = "Direct"
	broadcastTitle = "@all"
)

func mentionLink(m Message) string {
	if m.Link != "" {
		return m.Link
	}
	return MessageLink(m)
}

// FormatNotification formats a Report into Google Chat message chunks (<= 4000
// chars each). Direct mentions come first, then @all/@here broadcasts; each kind
// starts its own message with its own header, and a kind with zero mentions is
// omitted. Every returned chunk is posted as a separate Chat message.
func FormatNotification(report *Report) []string {
	if report == nil || report.TotalMentions == 0 {
		return nil
	}
	direct, broadcast := splitMentions(report)
	var chunks []string
	chunks = append(chunks, formatNotificationSection("📬", directTitle, direct)...)
	chunks = append(chunks, formatNotificationSection("📣", broadcastTitle, broadcast)...)
	return chunks
}

func formatNotificationSection(icon, title string, sec mentionSection) []string {
	if sec.Total == 0 {
		return nil
	}

	const maxChunk = 4000

	var allLines []string
	allLines = append(allLines, fmt.Sprintf("%s *%s %s* — %d across %d %s\n\n",
		icon,
		title,
		plural(sec.Total, "mention", "mentions"),
		sec.Total,
		len(sec.Spaces),
		plural(len(sec.Spaces), "space", "spaces")))

	for _, sm := range sec.Spaces {
		label := displaySpaceName(sm)
		for _, m := range sm.Mentions {
			text := truncate(strings.ReplaceAll(m.Text, "\n", " "), 100)
			line := fmt.Sprintf("  → *%s:* %s\n", label, text)
			if link := mentionLink(m); link != "" {
				if canUseChatLinkLabel(text) {
					line = fmt.Sprintf("  → *%s:* <%s|%s>\n", label, link, text)
				} else {
					line = fmt.Sprintf("%s    %s\n", line, link)
				}
			}
			allLines = append(allLines, line)
		}
	}

	var chunks []string
	var current strings.Builder
	for _, line := range allLines {
		if current.Len()+len(line) > maxChunk && current.Len() > 0 {
			chunks = append(chunks, strings.TrimRight(current.String(), "\n"))
			current.Reset()
		}
		current.WriteString(line)
	}
	if current.Len() > 0 {
		chunks = append(chunks, strings.TrimRight(current.String(), "\n"))
	}
	return chunks
}

// FormatCompact renders a short Markdown summary with clickable message links.
func FormatCompact(report *Report) string {
	if report == nil || report.TotalMentions == 0 {
		return "Google Chat: 0 unread mentions\n"
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Google Chat: %d unread %s across %d %s\n\n",
		report.TotalMentions,
		plural(report.TotalMentions, "mention", "mentions"),
		len(report.Spaces),
		plural(len(report.Spaces), "space", "spaces"))
	direct, broadcast := splitMentions(report)
	first := true
	for _, sec := range []struct {
		title string
		mentionSection
	}{{directTitle, direct}, {broadcastTitle, broadcast}} {
		if sec.Total == 0 {
			continue
		}
		if !first {
			sb.WriteString("\n")
		}
		first = false
		fmt.Fprintf(&sb, "%s %s (%d):\n", sec.title, plural(sec.Total, "mention", "mentions"), sec.Total)
		for _, sm := range sec.Spaces {
			label := displaySpaceName(sm)
			for _, m := range sm.Mentions {
				text := truncate(strings.ReplaceAll(m.Text, "\n", " "), 70)
				if link := mentionLink(m); link != "" {
					fmt.Fprintf(&sb, "- [%s](%s) — %s\n", escapeMarkdownLinkLabel(text), link, label)
				} else {
					fmt.Fprintf(&sb, "- %s — %s\n", text, label)
				}
			}
		}
	}
	if report.Urgent != nil && len(report.Urgent.UrgentItems) > 0 {
		fmt.Fprintf(&sb, "\nUrgent (%d, mode=%s):\n", len(report.Urgent.UrgentItems), report.Urgent.Mode)
		for _, u := range report.Urgent.UrgentItems {
			space := u.SpaceName
			if space == "" {
				space = "Direct message"
			}
			if u.Link != "" {
				fmt.Fprintf(&sb, "- [%s](%s) — %s (%s)\n", escapeMarkdownLinkLabel(truncate(u.TextExcerpt, 70)), u.Link, space, u.Escalation)
			} else {
				fmt.Fprintf(&sb, "- %s — %s (%s)\n", truncate(u.TextExcerpt, 70), space, u.Escalation)
			}
		}
	}
	return sb.String()
}

// FormatText renders a plain-text summary suitable for terminal reading.
func FormatText(report *Report) string {
	if report == nil || report.TotalMentions == 0 {
		return "No unread mentions.\n"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Unread %s: %d across %d %s\n",
		plural(report.TotalMentions, "mention", "mentions"),
		report.TotalMentions,
		len(report.Spaces),
		plural(len(report.Spaces), "space", "spaces"))
	direct, broadcast := splitMentions(report)
	for _, sec := range []struct {
		title string
		mentionSection
	}{{directTitle, direct}, {broadcastTitle, broadcast}} {
		if sec.Total == 0 {
			continue
		}
		fmt.Fprintf(&sb, "\n%s %s: %d across %d %s\n",
			sec.title,
			plural(sec.Total, "mention", "mentions"),
			sec.Total,
			len(sec.Spaces),
			plural(len(sec.Spaces), "space", "spaces"))
		for _, sm := range sec.Spaces {
			fmt.Fprintf(&sb, "\n%s (%d)\n", displaySpaceName(sm), len(sm.Mentions))
			for _, m := range sm.Mentions {
				text := truncate(strings.ReplaceAll(m.Text, "\n", " "), 120)
				if m.Sender != "" {
					fmt.Fprintf(&sb, "  - %s: %s\n", m.Sender, text)
				} else {
					fmt.Fprintf(&sb, "  - %s\n", text)
				}
				if link := mentionLink(m); link != "" {
					fmt.Fprintf(&sb, "    %s\n", link)
				}
			}
		}
	}
	if report.Urgent != nil && len(report.Urgent.UrgentItems) > 0 {
		fmt.Fprintf(&sb, "\nUrgent (%d, mode=%s)\n", len(report.Urgent.UrgentItems), report.Urgent.Mode)
		for _, u := range report.Urgent.UrgentItems {
			space := u.SpaceName
			if space == "" {
				space = "Direct message"
			}
			fmt.Fprintf(&sb, "  - [%s] %s (%s): %s\n", u.Escalation, space, u.Sender, truncate(u.TextExcerpt, 120))
			if u.Link != "" {
				fmt.Fprintf(&sb, "    %s\n", u.Link)
			}
		}
	}
	return sb.String()
}

func plural(n int, singular, many string) string {
	if n == 1 {
		return singular
	}
	return many
}

func truncate(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-3]) + "..."
}

func canUseChatLinkLabel(label string) bool {
	return !strings.ContainsAny(label, "<>|")
}

func escapeMarkdownLinkLabel(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `[`, `\[`)
	s = strings.ReplaceAll(s, `]`, `\]`)
	return s
}
