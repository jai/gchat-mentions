// Package sorter splits mentions into three groups: the ones that need the user, routine
// reminders, and mentions. Plain rules settle most of them. A decision model answers one
// yes/no question about the rest.
package sorter

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jai/gchat-mentions/internal/config"
	"github.com/jai/gchat-mentions/internal/gchat"
)

const (
	// DefaultAskPattern finds a question or a request.
	DefaultAskPattern = `(?i)\?|\b(can|could|would|will) (you|u)\b|\bplease\b|\bpls\b|\bplz\b|\bkindly\b|` +
		`\bneeds? (you|your)\b|\blet me know\b|\byour (approval|call|ok|decision|input)\b|` +
		`\bwaiting (for|on) you\b|\bif you('re| can| could)\b`
	// DefaultPRPattern finds a pull request: a link, owner/repo#12 or "PR 12".
	DefaultPRPattern = `/pull/\d+|[\w.-]+#\d+|\bPR #?\d+`
	// DefaultReviewPattern finds a request to review or approve one.
	DefaultReviewPattern = `(?i)\b(re-?)?(review|approve)|\blook\b`
	// DefaultQuestionThreshold is the lowest score that counts as a yes.
	DefaultQuestionThreshold = 0.5

	// recentMessages is how far back to look for the user's reply. It is high because alerts can fill
	// an incident thread after the user answers.
	recentMessages = 200
)

var (
	urlPattern      = regexp.MustCompile(`https?://\S+`)
	sentenceEnd     = regexp.MustCompile(`([.!?])\s+`)
	opensWithTag    = regexp.MustCompile(`(?i)^(hi |hey |hello |cc:? ?)?@\w`)
	zeroWidthSpaces = strings.NewReplacer("\u200b", "")
)

// AskFunc puts the yes/no question about msg to a decision model and returns the score of "yes".
type AskFunc func(ctx context.Context, msg gchat.Message, recent []gchat.Message) (float64, error)

// RecentFunc returns the newest messages of msg's conversation.
type RecentFunc func(ctx context.Context, msg gchat.Message, maxMsgs int) ([]gchat.Message, error)

// Sorter applies the configured rules. Ask and Recent are optional.
type Sorter struct {
	Ask    AskFunc
	Recent RecentFunc

	userName, userID                             string
	ownBots, askSenders, routineSenders          []string
	raisedHand, ask, pullRequest, review, ccUser *regexp.Regexp
	routine                                      []*regexp.Regexp
	threshold                                    float64
}

// New compiles the rules in cfg for one user.
func New(cfg config.SortConfig, userName, userID string) (*Sorter, error) {
	userName = strings.TrimSpace(userName)
	if userName == "" {
		return nil, fmt.Errorf("sort needs user_name")
	}
	s := &Sorter{
		userName:       userName,
		userID:         strings.TrimSpace(userID),
		ownBots:        cfg.OwnBots,
		askSenders:     cfg.AskSenders,
		routineSenders: cfg.RoutineSenders,
		threshold:      cfg.QuestionThreshold,
		ccUser:         regexp.MustCompile(`(?i)\bcc:?\s*(@[^@\n]*)*@` + regexp.QuoteMeta(userName)),
	}
	if s.threshold == 0 {
		s.threshold = DefaultQuestionThreshold
	}
	if s.threshold < 0 || s.threshold > 1 {
		return nil, fmt.Errorf("sort question_threshold %.2f must be in (0, 1]", s.threshold)
	}
	for _, p := range []struct {
		name, value, fallback string
		dst                   **regexp.Regexp
	}{
		{"raised_hand", cfg.RaisedHand, "", &s.raisedHand},
		{"ask_pattern", cfg.AskPattern, DefaultAskPattern, &s.ask},
		{"pr_pattern", cfg.PRPattern, DefaultPRPattern, &s.pullRequest},
		{"review_pattern", cfg.ReviewPattern, DefaultReviewPattern, &s.review},
	} {
		value := p.value
		if value == "" {
			value = p.fallback
		}
		if value == "" {
			continue
		}
		re, err := regexp.Compile(value)
		if err != nil {
			return nil, fmt.Errorf("sort %s: %w", p.name, err)
		}
		*p.dst = re
	}
	for _, p := range cfg.RoutinePatterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("sort routine_patterns: %w", err)
		}
		s.routine = append(s.routine, re)
	}
	return s, nil
}

// Rules applies the plain rules. An empty group means that they cannot settle msg.
func (s *Sorter) Rules(msg gchat.Message) (group, rule string) {
	text := zeroWidthSpaces.Replace(msg.Text)
	switch {
	case slices.Contains(s.ownBots, msg.Sender):
		if s.raisedHand != nil && s.raisedHand.MatchString(text) {
			return gchat.GroupNeedsYou, "raised hand"
		}
		return gchat.GroupMention, "own bot"
	case slices.Contains(s.routineSenders, msg.Sender):
		return gchat.GroupRoutine, "routine sender"
	case slices.ContainsFunc(s.routine, func(re *regexp.Regexp) bool { return re.MatchString(text) }):
		return gchat.GroupRoutine, "routine text"
	case slices.Contains(s.askSenders, msg.Sender):
		return gchat.GroupNeedsYou, "ask sender"
	case gchat.IsBroadcast(text):
		return gchat.GroupMention, "broadcast"
	case msg.SpaceType != "DIRECT_MESSAGE" && s.ccUser.MatchString(text):
		return gchat.GroupMention, "cc"
	}

	said := s.saidToUser(text, msg.SpaceType == "DIRECT_MESSAGE")
	if s.pullRequest.MatchString(said) && s.review.MatchString(said) {
		return gchat.GroupRoutine, "review request"
	}
	// A "?" inside a link is not a question.
	if s.ask.MatchString(urlPattern.ReplaceAllString(said, "")) {
		return gchat.GroupNeedsYou, "question or request"
	}
	return "", ""
}

// saidToUser returns the sentences from the user's tag up to a sentence that opens with someone
// else's tag. A direct message without a tag is all said to the user.
func (s *Sorter) saidToUser(text string, dm bool) string {
	tagged := func(t string) bool {
		return strings.Contains(t, "@"+s.userName) || (s.userID != "" && strings.Contains(t, "<"+s.userID+">"))
	}
	if dm && !tagged(text) {
		return text
	}
	var said []string
	on := false
	for sentence := range strings.SplitSeq(sentenceEnd.ReplaceAllString(text, "$1\n"), "\n") {
		if tagged(sentence) {
			on = true
		} else if opensWithTag.MatchString(strings.Trim(sentence, " •*-_")) {
			on = false
		}
		if on {
			said = append(said, sentence)
		}
	}
	return strings.Join(said, "\n")
}

// Sort returns the group of msg and the rule that decided it. When the model cannot answer, the
// message goes to the user, so that a failure hides nothing.
func (s *Sorter) Sort(ctx context.Context, msg gchat.Message) (group, rule string, err error) {
	group, rule = s.Rules(msg)
	if group == gchat.GroupRoutine || group == gchat.GroupMention {
		return group, rule, nil
	}

	var recent []gchat.Message
	if s.Recent != nil {
		if recent, err = s.Recent(ctx, msg, recentMessages); err != nil {
			err = fmt.Errorf("read the conversation: %w", err)
		}
	}
	if slices.ContainsFunc(recent, func(m gchat.Message) bool { return s.fromUser(m) && m.Time.After(msg.Time) }) {
		return gchat.GroupMention, "answered", nil
	}
	if group != "" {
		return group, rule, err
	}
	if s.Ask == nil {
		return gchat.GroupMention, "no question or request", err
	}
	score, askErr := s.Ask(ctx, msg, recent)
	if askErr != nil {
		return gchat.GroupNeedsYou, "undecided", askErr
	}
	if score >= s.threshold {
		return gchat.GroupNeedsYou, "model", err
	}
	return gchat.GroupMention, "model", err
}

func (s *Sorter) fromUser(m gchat.Message) bool {
	return strings.EqualFold(strings.TrimSpace(m.Sender), s.userName) || (s.userID != "" && m.Sender == s.userID)
}

// Apply sorts every mention in report. It sorts them all even when some fail, and returns the
// failures joined.
func (s *Sorter) Apply(ctx context.Context, report *gchat.Report) error {
	var errs []error
	report.Sorted = true
	for i := range report.Spaces {
		for j := range report.Spaces[i].Mentions {
			m := &report.Spaces[i].Mentions[j]
			var err error
			if m.Group, m.GroupRule, err = s.Sort(ctx, *m); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", m.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}
