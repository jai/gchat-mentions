package gchat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockCall struct {
	name string
	args []string
}

type mockExecutor struct {
	mu      sync.Mutex
	handler func(ctx context.Context, name string, args ...string) ([]byte, error)
	calls   []mockCall
}

func (m *mockExecutor) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cp := append([]string(nil), args...)
	m.mu.Lock()
	m.calls = append(m.calls, mockCall{name: name, args: cp})
	m.mu.Unlock()
	return m.handler(ctx, name, args...)
}

func TestFetchSpaces(t *testing.T) {
	exec := &mockExecutor{
		handler: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			tsv := strings.Join([]string{
				"RESOURCE\tDISPLAY_NAME\tTYPE",
				"spaces/AAA\tEngineering\tSPACE",
				"spaces/BBB\tDirect Chat\tDIRECT_MESSAGE",
				"malformed-line-without-tabs",
				"spaces/CCC\tAnnouncements\tSPACE",
			}, "\n")
			return []byte(tsv), nil
		},
	}

	f := NewFetcher(exec, "alice@example.com")
	spaces, err := f.FetchSpaces(context.Background())
	if err != nil {
		t.Fatalf("FetchSpaces() error: %v", err)
	}
	if len(spaces) != 3 {
		t.Fatalf("len(spaces) = %d, want 3: %+v", len(spaces), spaces)
	}
	if spaces[0] != (Space{ID: "spaces/AAA", Name: "Engineering", Type: "SPACE"}) {
		t.Fatalf("spaces[0] = %+v", spaces[0])
	}
	if spaces[1] != (Space{ID: "spaces/BBB", Name: "Direct Chat", Type: "DIRECT_MESSAGE"}) {
		t.Fatalf("spaces[1] = %+v", spaces[1])
	}
	if spaces[2] != (Space{ID: "spaces/CCC", Name: "Announcements", Type: "SPACE"}) {
		t.Fatalf("spaces[2] = %+v", spaces[2])
	}
}

func TestFetchMessages(t *testing.T) {
	tests := []struct {
		name     string
		payload  string
		wantLen  int
		wantLink string
	}{
		{
			name: "bare array",
			payload: `[{
				"resource": "spaces/AAA/messages/thr1.msg1",
				"sender": "Bob",
				"text": "Hey Alice",
				"createTime": "2026-01-02T03:04:05Z",
				"thread": "spaces/AAA/threads/thr1"
			}]`,
			wantLen:  1,
			wantLink: "https://chat.google.com/room/AAA/thr1/msg1?cls=10",
		},
		{
			name: "envelope object",
			payload: `{"messages":[{
				"resource": "spaces/AAA/messages/msg2",
				"sender": "Carol",
				"text": "Ping @all",
				"createTime": "2026-01-02T04:05:06Z",
				"thread": "spaces/AAA/threads/thr2"
			}]}`,
			wantLen:  1,
			wantLink: "https://chat.google.com/room/AAA/thr2/msg2?cls=10",
		},
		{
			name:    "empty output",
			payload: "   \n",
			wantLen: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exec := &mockExecutor{
				handler: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
					return []byte(tc.payload), nil
				},
			}
			f := NewFetcher(exec, "alice@example.com")
			msgs, err := f.FetchMessages(context.Background(), "spaces/AAA", FetchOptions{UnreadOnly: true, All: true})
			if err != nil {
				t.Fatalf("FetchMessages() error: %v", err)
			}
			if len(msgs) != tc.wantLen {
				t.Fatalf("len(msgs) = %d, want %d", len(msgs), tc.wantLen)
			}
			if tc.wantLen > 0 {
				if msgs[0].Link != tc.wantLink {
					t.Fatalf("Link = %q, want %q", msgs[0].Link, tc.wantLink)
				}
				if !msgs[0].Unread {
					t.Fatalf("Unread = false, want true")
				}
				if msgs[0].SpaceID != "spaces/AAA" {
					t.Fatalf("SpaceID = %q, want spaces/AAA", msgs[0].SpaceID)
				}
			}
		})
	}
}

func TestFilterSpacesByName(t *testing.T) {
	all := []Space{
		{ID: "spaces/1", Name: "Engineering", Type: "SPACE"},
		{ID: "spaces/2", Name: "Engineering TEST", Type: "SPACE"},
		{ID: "spaces/3", Name: "Direct Engineering", Type: "DIRECT_MESSAGE"},
		{ID: "spaces/4", Name: "Platform", Type: "SPACE"},
	}

	got := FilterSpacesByName(all, "eng", "test")
	if len(got) != 1 || got[0].ID != "spaces/1" {
		t.Fatalf("FilterSpacesByName() = %+v, want only spaces/1", got)
	}

	gotAll := FilterSpacesByName(all, "", "test")
	if len(gotAll) != 2 || gotAll[0].ID != "spaces/1" || gotAll[1].ID != "spaces/4" {
		t.Fatalf("FilterSpacesByName(all) = %+v, want spaces/1 and spaces/4", gotAll)
	}
}

func TestMessageLink(t *testing.T) {
	tests := []struct {
		name string
		msg  Message
		want string
	}{
		{
			name: "missing thread",
			msg:  Message{ID: "spaces/AAA/messages/thr1.msg1"},
			want: "",
		},
		{
			name: "malformed thread",
			msg:  Message{ID: "spaces/AAA/messages/thr1.msg1", Thread: "spaces/AAA"},
			want: "",
		},
		{
			name: "dot-delimited message ID",
			msg: Message{
				ID:     "spaces/AAA/messages/thr1.msg9",
				Thread: "spaces/AAA/threads/thr1",
			},
			want: "https://chat.google.com/room/AAA/thr1/msg9?cls=10",
		},
		{
			name: "plain message ID",
			msg: Message{
				ID:     "spaces/AAA/messages/msg9",
				Thread: "spaces/AAA/threads/thr1",
			},
			want: "https://chat.google.com/room/AAA/thr1/msg9?cls=10",
		},
		{
			name: "missing message ID falls back to thread link",
			msg: Message{
				ID:     "",
				Thread: "spaces/AAA/threads/thr1",
			},
			want: "https://chat.google.com/room/AAA/thr1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := MessageLink(tc.msg); got != tc.want {
				t.Fatalf("MessageLink() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMentionRule(t *testing.T) {
	rule := &MentionRule{
		UserID:      "users/1001",
		DisplayName: "Alice",
	}

	tests := []struct {
		name string
		msg  Message
		want bool
	}{
		{
			name: "word-boundary display name matches",
			msg:  Message{Sender: "Bob", Text: "Hey alice, can you review this?"},
			want: true,
		},
		{
			name: "substring inside another word does not match",
			msg:  Message{Sender: "Bob", Text: "No malice intended"},
			want: false,
		},
		{
			name: "user ID token matches",
			msg:  Message{Sender: "Bob", Text: "Paging <users/1001>"},
			want: true,
		},
		{
			name: "@all matches",
			msg:  Message{Sender: "Bob", Text: "Heads up @all deploy starts soon"},
			want: true,
		},
		{
			name: "@all respects word boundary",
			msg:  Message{Sender: "Bob", Text: "See @alligator notes"},
			want: false,
		},
		{
			name: "self excluded by user ID",
			msg:  Message{Sender: "users/1001", Text: "Reminder for @all and Alice"},
			want: false,
		},
		{
			name: "self excluded by display name",
			msg:  Message{Sender: " alice ", Text: "Reminder for @all"},
			want: false,
		},
		{
			name: "multibyte UTF-8 punctuation adjacent to display name matches",
			msg:  Message{Sender: "Bob", Text: "“Alice”—please review"},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := rule.Match(tc.msg); got != tc.want {
				t.Fatalf("Match(%+v) = %v, want %v", tc.msg, got, tc.want)
			}
		})
	}
}

func TestMentionRuleClassify(t *testing.T) {
	rule := &MentionRule{UserID: "users/1001", DisplayName: "Alice", IncludeDMs: true}

	tests := []struct {
		name          string
		msg           Message
		wantMatch     bool
		wantBroadcast bool
	}{
		{"display name is direct", Message{Sender: "Bob", Text: "Alice can you look?"}, true, false},
		{"user ID is direct", Message{Sender: "Bob", Text: "Paging <users/1001>"}, true, false},
		{"@all only is broadcast", Message{Sender: "Bob", Text: "Heads up @all"}, true, true},
		{"@here only is broadcast", Message{Sender: "Bob", Text: "@here standup"}, true, true},
		{"@all plus display name is direct", Message{Sender: "Bob", Text: "@all and especially Alice"}, true, false},
		{"@all plus user ID is direct", Message{Sender: "Bob", Text: "@all cc <users/1001>"}, true, false},
		{"DM with @all is direct", Message{Sender: "Bob", SpaceType: "DIRECT_MESSAGE", Text: "@all fyi"}, true, false},
		{"DM without mention is direct", Message{Sender: "Bob", SpaceType: "DIRECT_MESSAGE", Text: "hi"}, true, false},
		{"no mention", Message{Sender: "Bob", Text: "hello team"}, false, false},
		{"self @all excluded", Message{Sender: "users/1001", Text: "@all"}, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, b := rule.Classify(tc.msg)
			if m != tc.wantMatch || b != tc.wantBroadcast {
				t.Fatalf("Classify(%+v) = (%v, %v), want (%v, %v)", tc.msg, m, b, tc.wantMatch, tc.wantBroadcast)
			}
			if rule.Match(tc.msg) != tc.wantMatch {
				t.Fatalf("Match disagrees with Classify for %+v", tc.msg)
			}
		})
	}
}

func TestAtAllOnlyFilter(t *testing.T) {
	f := &AtAllOnlyFilter{
		SpaceNames:  []string{"announcements"},
		DisplayName: "Alice",
		UserID:      "users/1001",
	}

	if !f.Suppress(Message{SpaceName: "Company Announcements", Text: "Reminder @all"}) {
		t.Fatal("expected @all-only message in announcement space to be suppressed")
	}
	if f.Suppress(Message{SpaceName: "Company Announcements", Text: "@all and Alice please check"}) {
		t.Fatal("expected direct display-name mention in announcement space not to be suppressed")
	}
	if f.Suppress(Message{SpaceName: "Company Announcements", Text: "@all cc <users/1001>"}) {
		t.Fatal("expected direct user-ID mention in announcement space not to be suppressed")
	}
	if f.Suppress(Message{SpaceName: "Engineering", Text: "Reminder @all"}) {
		t.Fatal("expected @all message outside announcement space not to be suppressed")
	}
}

func TestTextPrefixFilter(t *testing.T) {
	f := &TextPrefixFilter{Prefixes: []string{"[bot]", "Daily digest:"}}

	if !f.Suppress(Message{Text: "  [BOT] deploy complete"}) {
		t.Fatal("expected matching prefix (case-insensitive, trimmed) to be suppressed")
	}
	if !f.Suppress(Message{Text: "daily digest: 3 items"}) {
		t.Fatal("expected second prefix to be suppressed")
	}
	if f.Suppress(Message{Text: "Hello [bot] world"}) {
		t.Fatal("expected non-prefix occurrence not to be suppressed")
	}
}

func TestFormatNotification(t *testing.T) {
	if got := FormatNotification(nil); got != nil {
		t.Fatalf("FormatNotification(nil) = %v, want nil", got)
	}
	if got := FormatNotification(&Report{}); got != nil {
		t.Fatalf("FormatNotification(empty) = %v, want nil", got)
	}

	report := &Report{
		TotalMentions: 2,
		Spaces: []SpaceMentions{
			{
				SpaceName: "Engineering",
				SpaceID:   "spaces/AAA",
				Mentions: []Message{
					{
						Text: "Clean label message",
						Link: "https://chat.google.com/room/AAA/t1/m1?cls=10",
					},
					{
						Text: "Check <users/1001> | urgent",
						Link: "https://chat.google.com/room/AAA/t2/m2?cls=10",
					},
				},
			},
		},
	}

	chunks := FormatNotification(report)
	if len(chunks) != 1 {
		t.Fatalf("len(chunks) = %d, want 1", len(chunks))
	}
	body := chunks[0]
	if !strings.Contains(body, "📬 *Direct mentions* — 2 across 1 space") {
		t.Fatalf("unexpected notification header:\n%s", body)
	}
	if !strings.Contains(body, "<https://chat.google.com/room/AAA/t1/m1?cls=10|Clean label message>") {
		t.Fatalf("expected inline chat link for safe label, got:\n%s", body)
	}
	if !strings.Contains(body, "Check <users/1001> | urgent\n    https://chat.google.com/room/AAA/t2/m2?cls=10") {
		t.Fatalf("expected fallback link on next line for label with <>|, got:\n%s", body)
	}

	// Chunking when total output exceeds 4000 characters.
	var many []Message
	for i := 0; i < 60; i++ {
		many = append(many, Message{
			Text: fmt.Sprintf("Message %02d %s", i, strings.Repeat("x", 70)),
			Link: fmt.Sprintf("https://chat.google.com/room/AAA/t%d/m%d?cls=10", i, i),
		})
	}
	bigChunks := FormatNotification(&Report{
		TotalMentions: len(many),
		Spaces: []SpaceMentions{
			{SpaceName: "Engineering", SpaceID: "spaces/AAA", Mentions: many},
		},
	})
	if len(bigChunks) < 2 {
		t.Fatalf("expected multiple chunks for large report, got %d", len(bigChunks))
	}
	for i, c := range bigChunks {
		if len(c) > 4000 {
			t.Fatalf("chunk %d length = %d, exceeds 4000", i, len(c))
		}
	}
}

func mixedReport() *Report {
	return &Report{
		TotalMentions: 4,
		Spaces: []SpaceMentions{
			{
				SpaceName: "Alpha",
				SpaceID:   "spaces/A",
				Mentions: []Message{
					{Sender: "Ops", Text: "Heads up @all", Link: "https://chat.google.com/room/A/t1/m1?cls=10", Broadcast: true},
					{Sender: "Carol", Text: "@all and Alice please check", Link: "https://chat.google.com/room/A/t2/m2?cls=10"},
				},
			},
			{
				SpaceName: "Beta",
				SpaceID:   "spaces/B",
				Mentions: []Message{
					{Sender: "Dan", Text: "@here lunch", Link: "https://chat.google.com/room/B/t1/m1?cls=10", Broadcast: true},
				},
			},
			{
				SpaceName: "Gamma",
				SpaceID:   "spaces/G",
				Mentions: []Message{
					{Sender: "Eve", Text: "Paging <users/1001>", Link: "https://chat.google.com/room/G/t1/m1?cls=10"},
				},
			},
		},
	}
}

func TestFormatNotificationSplitsDirectAndBroadcast(t *testing.T) {
	t.Run("both kinds become two messages, direct first", func(t *testing.T) {
		chunks := FormatNotification(mixedReport())
		if len(chunks) != 2 {
			t.Fatalf("len(chunks) = %d, want 2:\n%s", len(chunks), strings.Join(chunks, "\n---\n"))
		}
		direct, broadcast := chunks[0], chunks[1]
		if !strings.HasPrefix(direct, "📬 *Direct mentions* — 2 across 2 spaces\n\n") {
			t.Fatalf("unexpected direct header:\n%s", direct)
		}
		if !strings.Contains(direct, "@all and Alice please check") || !strings.Contains(direct, "Paging <users/1001>") {
			t.Fatalf("direct message missing direct mentions (incl. direct+@all):\n%s", direct)
		}
		if strings.Contains(direct, "Heads up @all") || strings.Contains(direct, "@here lunch") {
			t.Fatalf("direct message contains broadcast mentions:\n%s", direct)
		}
		if !strings.HasPrefix(broadcast, "📣 *@all mentions* — 2 across 2 spaces\n\n") {
			t.Fatalf("unexpected broadcast header:\n%s", broadcast)
		}
		if !strings.Contains(broadcast, "<https://chat.google.com/room/A/t1/m1?cls=10|Heads up @all>") ||
			!strings.Contains(broadcast, "*Beta:* <https://chat.google.com/room/B/t1/m1?cls=10|@here lunch>") {
			t.Fatalf("broadcast message missing broadcast mentions:\n%s", broadcast)
		}
		if strings.Contains(broadcast, "Alice please check") || strings.Contains(broadcast, "Paging") {
			t.Fatalf("broadcast message contains direct mentions:\n%s", broadcast)
		}
	})

	t.Run("direct only skips broadcast message", func(t *testing.T) {
		chunks := FormatNotification(&Report{
			TotalMentions: 1,
			Spaces:        []SpaceMentions{{SpaceName: "Gamma", SpaceID: "spaces/G", Mentions: []Message{{Text: "Hi Alice"}}}},
		})
		if len(chunks) != 1 || !strings.HasPrefix(chunks[0], "📬 *Direct mention* — 1 across 1 space\n") {
			t.Fatalf("chunks = %q", chunks)
		}
	})

	t.Run("broadcast only skips direct message", func(t *testing.T) {
		chunks := FormatNotification(&Report{
			TotalMentions: 1,
			Spaces:        []SpaceMentions{{SpaceName: "Alpha", SpaceID: "spaces/A", Mentions: []Message{{Text: "@all hi", Broadcast: true}}}},
		})
		if len(chunks) != 1 || !strings.HasPrefix(chunks[0], "📣 *@all mention* — 1 across 1 space\n") {
			t.Fatalf("chunks = %q", chunks)
		}
	})

	t.Run("each kind is chunked independently", func(t *testing.T) {
		var direct, broadcast []Message
		for i := 0; i < 60; i++ {
			direct = append(direct, Message{
				Text: fmt.Sprintf("Direct %02d %s", i, strings.Repeat("d", 70)),
				Link: fmt.Sprintf("https://chat.google.com/room/AAA/t%d/m%d?cls=10", i, i),
			})
			broadcast = append(broadcast, Message{
				Text:      fmt.Sprintf("@all %02d %s", i, strings.Repeat("b", 70)),
				Link:      fmt.Sprintf("https://chat.google.com/room/BBB/t%d/m%d?cls=10", i, i),
				Broadcast: true,
			})
		}
		chunks := FormatNotification(&Report{
			TotalMentions: 120,
			Spaces: []SpaceMentions{
				{SpaceName: "Engineering", SpaceID: "spaces/AAA", Mentions: direct},
				{SpaceName: "General", SpaceID: "spaces/BBB", Mentions: broadcast},
			},
		})
		if len(chunks) < 4 {
			t.Fatalf("expected >= 4 chunks (>= 2 per kind), got %d", len(chunks))
		}
		if !strings.HasPrefix(chunks[0], "📬 *Direct mentions* — 60 across 1 space") {
			t.Fatalf("first chunk should start the direct message:\n%s", chunks[0])
		}
		seenBroadcast := false
		headers := 0
		for i, c := range chunks {
			if len(c) > 4000 {
				t.Fatalf("chunk %d length = %d, exceeds 4000", i, len(c))
			}
			hasD := strings.Contains(c, "Direct ")
			hasB := strings.Contains(c, "→ *General:*")
			if hasD && hasB {
				t.Fatalf("chunk %d mixes direct and broadcast mentions", i)
			}
			if hasB {
				seenBroadcast = true
			} else if seenBroadcast {
				t.Fatalf("direct chunk %d came after a broadcast chunk", i)
			}
			if strings.HasPrefix(c, "📬 ") || strings.HasPrefix(c, "📣 ") {
				headers++
			}
		}
		if headers != 2 {
			t.Fatalf("headers = %d, want 2 (one per kind)", headers)
		}
		idx := -1
		for i, c := range chunks {
			if strings.HasPrefix(c, "📣 *@all mentions* — 60 across 1 space") {
				idx = i
			}
		}
		if idx < 2 {
			t.Fatalf("broadcast header chunk index = %d, want >= 2", idx)
		}
	})
}

func TestFormatCompactAndTextSplitSections(t *testing.T) {
	report := mixedReport()

	compact := FormatCompact(report)
	if !strings.HasPrefix(compact, "Google Chat: 4 unread mentions across 3 spaces\n\n") {
		t.Fatalf("unexpected compact header:\n%s", compact)
	}
	di := strings.Index(compact, "Direct mentions (2):\n")
	bi := strings.Index(compact, "@all mentions (2):\n")
	if di < 0 || bi < 0 || di > bi {
		t.Fatalf("expected Direct section before @all section:\n%s", compact)
	}
	if !strings.Contains(compact[di:bi], "@all and Alice please check") || strings.Contains(compact[di:bi], "Heads up") {
		t.Fatalf("compact direct section wrong:\n%s", compact)
	}
	if !strings.Contains(compact[bi:], "Heads up @all") || strings.Contains(compact[bi:], "Paging") {
		t.Fatalf("compact @all section wrong:\n%s", compact)
	}

	text := FormatText(report)
	if !strings.HasPrefix(text, "Unread mentions: 4 across 3 spaces\n") {
		t.Fatalf("unexpected text header:\n%s", text)
	}
	di = strings.Index(text, "Direct mentions: 2 across 2 spaces\n")
	bi = strings.Index(text, "@all mentions: 2 across 2 spaces\n")
	if di < 0 || bi < 0 || di > bi {
		t.Fatalf("expected Direct section before @all section:\n%s", text)
	}
	if !strings.Contains(text[di:bi], "Alpha (1)\n  - Carol: @all and Alice please check") {
		t.Fatalf("text direct section wrong:\n%s", text)
	}
	if !strings.Contains(text[bi:], "Alpha (1)\n  - Ops: Heads up @all") {
		t.Fatalf("text @all section wrong:\n%s", text)
	}

	onlyBroadcast := FormatCompact(&Report{
		TotalMentions: 1,
		Spaces:        []SpaceMentions{{SpaceName: "Alpha", Mentions: []Message{{Text: "@all hi", Broadcast: true}}}},
	})
	if strings.Contains(onlyBroadcast, "Direct") || !strings.Contains(onlyBroadcast, "@all mention (1):") {
		t.Fatalf("broadcast-only compact output wrong:\n%s", onlyBroadcast)
	}
}

func TestNotifySendsSeparateMessagesPerKind(t *testing.T) {
	exec := &mockExecutor{handler: func(context.Context, string, ...string) ([]byte, error) { return []byte("{}"), nil }}
	f := NewFetcher(exec, "alice@example.com")
	if err := f.Notify(context.Background(), "spaces/NOTIFY", mixedReport()); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}
	if len(exec.calls) != 2 {
		t.Fatalf("send calls = %d, want 2", len(exec.calls))
	}
	textArg := func(args []string) string {
		for i, a := range args {
			if a == "--text" && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	if !strings.HasPrefix(textArg(exec.calls[0].args), "📬 *Direct mentions*") {
		t.Fatalf("first send = %q", textArg(exec.calls[0].args))
	}
	if !strings.HasPrefix(textArg(exec.calls[1].args), "📣 *@all mentions*") {
		t.Fatalf("second send = %q", textArg(exec.calls[1].args))
	}
}

func TestFormatCompactAndText(t *testing.T) {
	if got := FormatCompact(&Report{}); got != "Google Chat: 0 unread mentions\n" {
		t.Fatalf("FormatCompact(empty) = %q", got)
	}
	if got := FormatText(&Report{}); got != "No unread mentions.\n" {
		t.Fatalf("FormatText(empty) = %q", got)
	}

	report := &Report{
		TotalMentions: 2,
		Spaces: []SpaceMentions{
			{
				SpaceName: "Engineering",
				SpaceID:   "spaces/AAA",
				Mentions: []Message{
					{
						Sender: "Bob",
						Text:   "Review [PR #42]",
						Link:   "https://chat.google.com/room/AAA/t1/m1?cls=10",
					},
					{
						Text: "No link message",
					},
				},
			},
		},
	}

	compact := FormatCompact(report)
	if !strings.Contains(compact, "Google Chat: 2 unread mentions across 1 space\n") {
		t.Fatalf("unexpected compact header:\n%s", compact)
	}
	if !strings.Contains(compact, `- [Review \[PR #42\]](https://chat.google.com/room/AAA/t1/m1?cls=10) — Engineering`) {
		t.Fatalf("expected escaped markdown link in compact output:\n%s", compact)
	}
	if !strings.Contains(compact, "- No link message — Engineering") {
		t.Fatalf("expected plain bullet for message without link:\n%s", compact)
	}

	text := FormatText(report)
	if !strings.Contains(text, "Unread mentions: 2 across 1 space\n") {
		t.Fatalf("unexpected text header:\n%s", text)
	}
	if !strings.Contains(text, "  - Bob: Review [PR #42]\n    https://chat.google.com/room/AAA/t1/m1?cls=10\n") {
		t.Fatalf("expected sender + link in text output:\n%s", text)
	}
	if !strings.Contains(text, "  - No link message\n") {
		t.Fatalf("expected senderless bullet in text output:\n%s", text)
	}
}

func TestPollEndToEnd(t *testing.T) {
	fixedNow := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)

	exec := &mockExecutor{
		handler: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) >= 3 && args[0] == "chat" && args[1] == "spaces" && args[2] == "list" {
				tsv := strings.Join([]string{
					"RESOURCE\tDISPLAY_NAME\tTYPE",
					"spaces/Z\tZeta\tSPACE",
					"spaces/A\tAlpha\tSPACE",
					"spaces/ANN\tAnnouncements\tSPACE",
					"spaces/ERR\tBroken\tSPACE",
					"spaces/SKIP\tSandbox TEST\tSPACE",
				}, "\n")
				return []byte(tsv), nil
			}
			if len(args) >= 4 && args[0] == "chat" && args[1] == "messages" && args[2] == "list" {
				switch args[3] {
				case "spaces/Z":
					return []byte(`[
						{"resource":"spaces/Z/messages/t1.m1","sender":"Bob","text":"Hey Alice","createTime":"2026-05-10T11:00:00Z","thread":"spaces/Z/threads/t1"},
						{"resource":"spaces/Z/messages/t2.m2","sender":"Bot","text":"[bot] Alice automated notice","createTime":"2026-05-10T11:05:00Z","thread":"spaces/Z/threads/t2"}
					]`), nil
				case "spaces/A":
					return []byte(`[
						{"resource":"spaces/A/messages/t1.m1","sender":"Carol","text":"Paging <users/1001>","createTime":"2026-05-10T10:00:00Z","thread":"spaces/A/threads/t1"},
						{"resource":"spaces/A/messages/t2.m2","sender":"Alice","text":"Self ping @all","createTime":"2026-05-10T10:01:00Z","thread":"spaces/A/threads/t2"}
					]`), nil
				case "spaces/ANN":
					return []byte(`[
						{"resource":"spaces/ANN/messages/t1.m1","sender":"Ops","text":"Heads up @all","createTime":"2026-05-10T09:00:00Z","thread":"spaces/ANN/threads/t1"}
					]`), nil
				case "spaces/ERR":
					return nil, errors.New("permission denied")
				}
			}
			return nil, fmt.Errorf("unexpected command args: %v", args)
		},
	}

	fetcher := NewFetcher(exec, "alice@example.com")
	report, err := Poll(context.Background(), fetcher, PollOptions{
		Account:            "alice@example.com",
		UserName:           "Alice",
		UserID:             "users/1001",
		ExcludeSpaces:      []string{"TEST"},
		AnnouncementSpaces: []string{"Announcements"},
		IgnorePrefixes:     []string{"[bot]"},
		Concurrency:        3,
		Now:                func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("Poll() error: %v", err)
	}

	if !report.CheckedAt.Equal(fixedNow) {
		t.Fatalf("CheckedAt = %v, want %v", report.CheckedAt, fixedNow)
	}
	if report.TotalMentions != 2 {
		t.Fatalf("TotalMentions = %d, want 2 (got spaces: %+v)", report.TotalMentions, report.Spaces)
	}
	if len(report.Spaces) != 2 {
		t.Fatalf("len(report.Spaces) = %d, want 2", len(report.Spaces))
	}
	// Alphabetical sorting: Alpha before Zeta.
	if report.Spaces[0].SpaceName != "Alpha" || report.Spaces[1].SpaceName != "Zeta" {
		t.Fatalf("space order = [%s, %s], want [Alpha, Zeta]", report.Spaces[0].SpaceName, report.Spaces[1].SpaceName)
	}
	if len(report.Spaces[0].Mentions) != 1 || report.Spaces[0].Mentions[0].Text != "Paging <users/1001>" {
		t.Fatalf("Alpha mentions = %+v", report.Spaces[0].Mentions)
	}
	if len(report.Spaces[1].Mentions) != 1 || report.Spaces[1].Mentions[0].Text != "Hey Alice" {
		t.Fatalf("Zeta mentions = %+v", report.Spaces[1].Mentions)
	}
	for _, sm := range report.Spaces {
		for _, m := range sm.Mentions {
			if m.Broadcast {
				t.Fatalf("direct mention %q marked broadcast", m.Text)
			}
		}
	}
	if len(report.Errors) != 1 || !strings.Contains(report.Errors[0], "Broken (spaces/ERR)") {
		t.Fatalf("Errors = %v, want single error for Broken (spaces/ERR)", report.Errors)
	}
}

func TestPollAllSpacesFailedReturnsError(t *testing.T) {
	exec := &mockExecutor{
		handler: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) >= 3 && args[0] == "chat" && args[1] == "spaces" && args[2] == "list" {
				return []byte("RESOURCE\tDISPLAY_NAME\tTYPE\nspaces/A\tAlpha\tSPACE\n"), nil
			}
			return nil, errors.New("auth expired")
		},
	}

	fetcher := NewFetcher(exec, "alice@example.com")
	if _, err := Poll(context.Background(), fetcher, PollOptions{Account: "alice@example.com", UserName: "Alice"}); err == nil {
		t.Fatal("expected error when every space fetch fails, got nil")
	}
}

func TestFetchActiveSpacesStopsAtCutoffAndIncludesDMs(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	exec := &mockExecutor{
		handler: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) >= 5 && args[0] == "api" && args[1] == "call" && args[4] == "spaces.list" {
				return []byte(`{
					"spaces": [
						{"name":"spaces/NEW","displayName":"Active Room","spaceType":"SPACE","lastActiveTime":"2026-06-01T11:30:00Z"},
						{"name":"spaces/DM1","displayName":"","spaceType":"DIRECT_MESSAGE","lastActiveTime":"2026-06-01T11:00:00Z"},
						{"name":"spaces/OLD","displayName":"Old Room","spaceType":"SPACE","lastActiveTime":"2026-05-01T00:00:00Z"}
					],
					"nextPageToken": "page2-should-not-be-fetched"
				}`), nil
			}
			if len(args) >= 4 && args[0] == "chat" && args[1] == "messages" && args[2] == "list" {
				if args[3] == "spaces/DM1" {
					return []byte(`[{"resource":"spaces/DM1/messages/t1.m1","sender":"Bob","text":"Are you free?","createTime":"2026-06-01T11:00:00Z","thread":"spaces/DM1/threads/t1"}]`), nil
				}
				return []byte(`[]`), nil
			}
			return nil, fmt.Errorf("unexpected args: %v", args)
		},
	}

	fetcher := NewFetcher(exec, "alice@example.com")
	report, err := Poll(context.Background(), fetcher, PollOptions{
		Account:      "alice@example.com",
		UserName:     "Alice",
		IncludeDMs:   true,
		ActiveWithin: 6 * time.Hour,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Poll() error: %v", err)
	}
	if report.TotalMentions != 1 || len(report.Spaces) != 1 {
		t.Fatalf("expected 1 DM mention, got %+v", report)
	}
	m := report.Spaces[0].Mentions[0]
	if m.SpaceType != "DIRECT_MESSAGE" || m.Link != "https://chat.google.com/dm/DM1/t1" {
		t.Fatalf("unexpected DM message/link: %+v", m)
	}
	// Ensure spaces/OLD was never polled.
	for _, c := range exec.calls {
		if len(c.args) >= 4 && c.args[3] == "spaces/OLD" {
			t.Fatal("expected spaces/OLD to be pruned by active_within")
		}
	}
}

func TestPollMarksBroadcastMentions(t *testing.T) {
	exec := &mockExecutor{
		handler: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) >= 3 && args[0] == "chat" && args[1] == "spaces" && args[2] == "list" {
				return []byte("RESOURCE\tDISPLAY_NAME\tTYPE\nspaces/G\tGeneral\tSPACE\nspaces/ANN\tAnnouncements\tSPACE\n"), nil
			}
			if len(args) >= 4 && args[0] == "chat" && args[1] == "messages" && args[2] == "list" {
				switch args[3] {
				case "spaces/G":
					return []byte(`[
						{"resource":"spaces/G/messages/t1.m1","sender":"Bob","text":"@all deploy at 5","createTime":"2026-05-10T11:00:00Z","thread":"spaces/G/threads/t1"},
						{"resource":"spaces/G/messages/t2.m2","sender":"Bob","text":"@all esp. Alice","createTime":"2026-05-10T11:01:00Z","thread":"spaces/G/threads/t2"}
					]`), nil
				case "spaces/ANN":
					return []byte(`[{"resource":"spaces/ANN/messages/t1.m1","sender":"Ops","text":"@here all hands","createTime":"2026-05-10T09:00:00Z","thread":"spaces/ANN/threads/t1"}]`), nil
				}
			}
			return nil, fmt.Errorf("unexpected command args: %v", args)
		},
	}
	report, err := Poll(context.Background(), NewFetcher(exec, "alice@example.com"), PollOptions{
		Account:            "alice@example.com",
		UserName:           "Alice",
		UserID:             "users/1001",
		AnnouncementSpaces: []string{"Announcements"},
	})
	if err != nil {
		t.Fatalf("Poll() error: %v", err)
	}
	if report.TotalMentions != 2 || len(report.Spaces) != 1 {
		t.Fatalf("report = %+v, want 2 mentions in General only (announcement @here muted)", report)
	}
	got := map[string]bool{}
	for _, m := range report.Spaces[0].Mentions {
		got[m.Text] = m.Broadcast
	}
	if !got["@all deploy at 5"] {
		t.Fatalf("@all-only mention should be broadcast: %v", got)
	}
	if b, ok := got["@all esp. Alice"]; !ok || b {
		t.Fatalf("@all + display name should be direct: %v", got)
	}
}
