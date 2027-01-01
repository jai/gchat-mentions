package gchat

import (
	"fmt"
	"slices"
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

// mentionSection is one part of the digest, keeping the report's space ordering.
type mentionSection struct {
	Icon   string
	Title  string
	Spaces []SpaceMentions
	Total  int
}

// sections splits a report's mentions for the digest and drops the empty parts. A sorted report
// has one part for each group. Otherwise direct mentions (by user ID, display name, or DM) come
// before @all/@here-only broadcasts, using Message.Broadcast.
func sections(report *Report) []mentionSection {
	parts := []mentionSection{{Icon: "📬", Title: "Direct mentions"}, {Icon: "📣", Title: "@all mentions"}}
	part := func(m Message) int {
		if m.Broadcast {
			return 1
		}
		return 0
	}
	if report.Sorted {
		groups := []string{GroupNeedsYou, GroupRoutine, GroupMention}
		parts = []mentionSection{{Icon: "🙋", Title: "Needs you"}, {Icon: "🔁", Title: "Routine"}, {Icon: "💬", Title: "Mentions"}}
		part = func(m Message) int { return max(slices.Index(groups, m.Group), 0) }
	}

	for _, sm := range report.Spaces {
		split := make([][]Message, len(parts))
		for _, m := range sm.Mentions {
			i := part(m)
			split[i] = append(split[i], m)
		}
		for i, mentions := range split {
			if len(mentions) == 0 {
				continue
			}
			only := sm
			only.Mentions = mentions
			parts[i].Spaces = append(parts[i].Spaces, only)
			parts[i].Total += len(mentions)
		}
	}
	return slices.DeleteFunc(parts, func(p mentionSection) bool { return p.Total == 0 })
}

// heading is the section title, in the singular for one "... mentions" message.
func (p mentionSection) heading() string {
	if p.Total == 1 && strings.HasSuffix(p.Title, "mentions") {
		return strings.TrimSuffix(p.Title, "s")
	}
	return p.Title
}

func mentionLink(m Message) string {
	if m.Link != "" {
		return m.Link
	}
	return MessageLink(m)
}

// FormatNotification formats a Report into Google Chat message chunks (<= 4000
// chars each). Each section starts its own message with its own header. Every
// returned chunk is posted as a separate Chat message.
func FormatNotification(report *Report) []string {
	if report == nil || report.TotalMentions == 0 {
		return nil
	}
	var chunks []string
	for _, sec := range sections(report) {
		chunks = append(chunks, formatNotificationSection(sec)...)
	}
	return chunks
}

func formatNotificationSection(sec mentionSection) []string {
	const maxChunk = 4000

	var allLines []string
	allLines = append(allLines, fmt.Sprintf("%s *%s* — %d across %d %s\n\n",
		sec.Icon,
		sec.heading(),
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
	for i, sec := range sections(report) {
		if i > 0 {
			sb.WriteString("\n")
		}
		fmt.Fprintf(&sb, "%s (%d):\n", sec.heading(), sec.Total)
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
	for _, sec := range sections(report) {
		fmt.Fprintf(&sb, "\n%s: %d across %d %s\n",
			sec.heading(),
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
