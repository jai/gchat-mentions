package sorter

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
	"github.com/jai/gchat-mentions/internal/gchat"
)

var now = time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)

func newSorter(t *testing.T) *Sorter {
	t.Helper()
	s, err := New(config.SortConfig{
		OwnBots:         []string{"MyBot"},
		RaisedHand:      `(?m)^\s*🙋`,
		AskSenders:      []string{"HelpDesk"},
		RoutineSenders:  []string{"ReviewBot"},
		RoutinePatterns: []string{`(?i)stale ticket check`},
	}, "Alex Doe", "users/1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func space(sender, text string) gchat.Message {
	return gchat.Message{ID: "m", Sender: sender, Text: text, SpaceType: "SPACE", Time: now}
}

func dm(sender, text string) gchat.Message {
	m := space(sender, text)
	m.SpaceType = "DIRECT_MESSAGE"
	return m
}

func TestRules(t *testing.T) {
	const needs, routine, mention, open = gchat.GroupNeedsYou, gchat.GroupRoutine, gchat.GroupMention, ""
	for name, tc := range map[string]struct {
		msg   gchat.Message
		group string
	}{
		"own bot reports progress":          {dm("MyBot", "Shall I check? I'll check."), mention},
		"own bot raises its hand":           {dm("MyBot", "Job result:\n🙋 Can I deploy?"), needs},
		"routine sender":                    {space("ReviewBot", "@Alex Doe your PR is approved. Can you merge?"), routine},
		"routine text from a person":        {space("Sam", "Stale ticket check\n@Alex Doe please update T-1"), routine},
		"ask sender without an ask word":    {space("HelpDesk", "@Kim Lee checks first. @Alex Doe then approve the swap."), needs},
		"broadcast":                         {space("Sam", "@all please join the town hall"), mention},
		"tagged at the end of a broadcast":  {space("Sam", "@all Need help? Please ask @Alex Doe"), mention},
		"cc":                                {space("Sam", "Can you check this @Kim Lee? cc @Alex Doe"), mention},
		"cc after another name":             {space("Sam", "Can you check? cc: @Kim Lee, @Alex Doe"), mention},
		"question":                          {space("Sam", "@Alex Doe are we good to deploy?"), needs},
		"request before the tag":            {space("Sam", "Could you approve this @Alex Doe"), needs},
		"request in the next sentence":      {space("Sam", "@Alex Doe the job failed. Please restart it."), needs},
		"tag by user ID":                    {space("Sam", "<users/1> can you help"), needs},
		"zero-width space before the tag":   {space("Sam", "\u200b@Alex Doe can you help"), needs},
		"two people asked":                  {space("Sam", "@Alex Doe @Kim Lee can we deploy?"), needs},
		"someone else asked, next sentence": {space("Sam", "@Alex Doe it is fixed.\n@Kim Lee can you check?"), open},
		"someone else asked, before":        {space("Sam", "@Kim Lee can you check?\nThanks for the fix @Alex Doe"), open},
		"thanks":                            {space("Sam", "Thank you @Alex Doe"), open},
		"question mark in a link":           {space("Sam", "@Alex Doe https://example.com/a?b=1"), open},
		"review request with a link":        {space("Sam", "@Alex Doe please review https://example.com/o/r/pull/12"), routine},
		"review request, short form":        {space("Sam", "@Alex Doe could you have a look at org/repo#12?"), routine},
		"review of something else":          {space("Sam", "@Alex Doe please review the notice"), needs},
		"PR of someone else":                {space("Sam", "@Alex Doe can you call me?\n@Kim Lee please review PR 12"), needs},
		"dm question":                       {dm("Sam", "did you get the invoice?"), needs},
		"dm without a question":             {dm("Sam", "All done"), open},
	} {
		t.Run(name, func(t *testing.T) {
			if group, rule := newSorter(t).Rules(tc.msg); group != tc.group {
				t.Errorf("group = %q (%s), want %q", group, rule, tc.group)
			}
		})
	}
}

func TestSortAsksTheModelOnlyWhenNoRuleSettles(t *testing.T) {
	asked := 0
	s := newSorter(t)
	for _, tc := range []struct {
		name  string
		msg   gchat.Message
		score float64
		err   error
		want  string
		asked int
	}{
		{"settled by a rule", space("Sam", "@Alex Doe can you help?"), 0, nil, gchat.GroupNeedsYou, 0},
		{"model says yes", space("Sam", "@Alex Doe reminder to run the script"), 0.5, nil, gchat.GroupNeedsYou, 1},
		{"model says no", space("Sam", "Thanks @Alex Doe"), 0.49, nil, gchat.GroupMention, 1},
		{"model fails", space("Sam", "Thanks @Alex Doe"), 0, errors.New("down"), gchat.GroupNeedsYou, 1},
	} {
		asked = 0
		s.Ask = func(context.Context, gchat.Message, []gchat.Message) (float64, error) {
			asked++
			return tc.score, tc.err
		}
		group, rule, err := s.Sort(t.Context(), tc.msg)
		if group != tc.want || asked != tc.asked || !errors.Is(err, tc.err) {
			t.Errorf("%s: group=%q (%s) asked=%d err=%v", tc.name, group, rule, asked, err)
		}
	}
}

func TestSortAnsweredMessage(t *testing.T) {
	s := newSorter(t)
	msg := space("Sam", "@Alex Doe can you help?")
	for name, tc := range map[string]struct {
		reply gchat.Message
		want  string
	}{
		"user replied later":   {gchat.Message{Sender: "Alex Doe", Time: now.Add(time.Minute)}, gchat.GroupMention},
		"user wrote before":    {gchat.Message{Sender: "Alex Doe", Time: now.Add(-time.Minute)}, gchat.GroupNeedsYou},
		"someone else replied": {gchat.Message{Sender: "Kim Lee", Time: now.Add(time.Minute)}, gchat.GroupNeedsYou},
	} {
		s.Recent = func(context.Context, gchat.Message, int) ([]gchat.Message, error) {
			return []gchat.Message{tc.reply}, nil
		}
		if group, _, err := s.Sort(t.Context(), msg); group != tc.want || err != nil {
			t.Errorf("%s: group=%q err=%v, want %q", name, group, err, tc.want)
		}
	}
}

func TestApplySortsEveryMentionAndReportsFailures(t *testing.T) {
	s := newSorter(t)
	s.Ask = func(context.Context, gchat.Message, []gchat.Message) (float64, error) { return 0, errors.New("down") }
	report := &gchat.Report{Spaces: []gchat.SpaceMentions{{Mentions: []gchat.Message{
		space("Sam", "Thanks @Alex Doe"), space("ReviewBot", "@Alex Doe ready"),
	}}}}
	err := s.Apply(t.Context(), report)
	if err == nil || !strings.Contains(err.Error(), "down") {
		t.Errorf("err = %v", err)
	}
	got := report.Spaces[0].Mentions
	if !report.Sorted || got[0].Group != gchat.GroupNeedsYou || got[0].GroupRule != "undecided" || got[1].Group != gchat.GroupRoutine {
		t.Errorf("sorted=%v mentions=%+v", report.Sorted, got)
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	for name, cfg := range map[string]config.SortConfig{
		"pattern":         {AskPattern: "("},
		"routine pattern": {RoutinePatterns: []string{"("}},
		"threshold":       {QuestionThreshold: 1.5},
	} {
		if _, err := New(cfg, "Alex Doe", ""); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := New(config.SortConfig{}, " ", "users/1"); err == nil {
		t.Error("empty user name: no error")
	}
}

// A reply still counts after alerts fill the thread.
func TestSortFindsAReplyBuriedInABusyThread(t *testing.T) {
	s := newSorter(t)
	thread := []gchat.Message{{ID: "reply", Sender: "Alex Doe", Time: now.Add(time.Minute)}}
	for i := range 40 {
		thread = append(thread, gchat.Message{ID: "alert", Sender: "Alerts", Time: now.Add(time.Duration(i+2) * time.Minute)})
	}
	s.Recent = func(_ context.Context, _ gchat.Message, limit int) ([]gchat.Message, error) {
		return thread[max(0, len(thread)-limit):], nil
	}
	if group, rule, err := s.Sort(t.Context(), space("Sam", "@Alex Doe can you post this?")); group != gchat.GroupMention || rule != "answered" || err != nil {
		t.Errorf("got %q, %q, %v; want the reply found", group, rule, err)
	}
}
