package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tewecske/pollvotr/internal/locale"
)

const (
	// MaintenanceJobPollRetention closes idle polls, warns creators, and
	// deletes polls a year after they closed.
	MaintenanceJobPollRetention = "poll_retention"

	// PollWarningMonths is the age of a closed poll when its creator is warned.
	PollWarningMonths = 11
	// PollRetentionMonths is the age of a closed poll when it is deleted.
	PollRetentionMonths = 12
	// PollWarningGrace is the least time between the warning and the deletion.
	PollWarningGrace = 25 * 24 * time.Hour

	pollRetentionSubjectID = "mail.poll_retention.subject"
	pollRetentionBodyID    = "mail.poll_retention.body"
)

// ErrInvalidPollRetentionConfig identifies missing retention collaborators.
var ErrInvalidPollRetentionConfig = errors.New("service: invalid poll retention config")

// RetentionPoll is a closed poll whose creator is due a warning.
type RetentionPoll struct {
	ID       int64
	Slug     string
	Title    string
	ClosedAt int64
	Email    string
	Locale   string
}

// PollRetentionRepository persists the poll retention steps.
type PollRetentionRepository interface {
	// CloseIdlePolls closes open polls without a deadline idle since before
	// idleBefore and returns how many it closed.
	CloseIdlePolls(ctx context.Context, idleBefore, now int64) (int, error)
	// ListPollsToWarn returns unwarned polls closed at or before closedBefore
	// whose creator has an email address.
	ListPollsToWarn(ctx context.Context, closedBefore int64) ([]RetentionPoll, error)
	// MarkPollWarned records the warning; false means the poll changed meanwhile.
	MarkPollWarned(ctx context.Context, pollID, warnedAt, closedBefore int64) (bool, error)
	// DeleteExpiredPolls removes polls closed at or before closedBefore whose
	// creator has no email or was warned at or before warnedBefore.
	DeleteExpiredPolls(ctx context.Context, closedBefore, warnedBefore int64) (int, error)
}

// MailTranslator renders catalog messages for the retention mail.
type MailTranslator interface {
	Translate(language locale.Code, id string, values map[string]string) (string, error)
}

// PollRetentionService runs the poll lifecycle cleanup.
type PollRetentionService struct {
	polls     PollRetentionRepository
	mail      MailSender
	messages  MailTranslator
	publicURL string
	now       func() time.Time
}

// NewPollRetentionService constructs the service. publicURL is the externally
// visible base URL used in the warning mail's poll link.
func NewPollRetentionService(polls PollRetentionRepository, mail MailSender, messages MailTranslator, publicURL string) (*PollRetentionService, error) {
	if polls == nil || mail == nil || messages == nil || strings.TrimSpace(publicURL) == "" {
		return nil, ErrInvalidPollRetentionConfig
	}
	return &PollRetentionService{
		polls: polls, mail: mail, messages: messages,
		publicURL: strings.TrimRight(publicURL, "/"), now: time.Now,
	}, nil
}

// Run closes idle polls, sends the due warnings, and deletes expired polls. It
// returns the number of polls closed, warned, and deleted. A failed mail is
// retried by the next run and reported as an error after the other steps.
func (s *PollRetentionService) Run(ctx context.Context) (int, error) {
	now := s.now()
	total := 0

	closed, err := s.polls.CloseIdlePolls(ctx, now.AddDate(-1, 0, 0).Unix(), now.Unix())
	if err != nil {
		return total, fmt.Errorf("close idle polls: %w", err)
	}
	total += closed

	warned, failed, err := s.warn(ctx, now)
	total += warned
	if err != nil {
		return total, err
	}

	deleted, err := s.polls.DeleteExpiredPolls(ctx, now.AddDate(-1, 0, 0).Unix(), now.Add(-PollWarningGrace).Unix())
	total += deleted
	if err != nil {
		return total, fmt.Errorf("delete expired polls: %w", err)
	}
	if failed > 0 {
		return total, fmt.Errorf("poll retention: %d warning mails failed, retrying next run", failed)
	}
	return total, nil
}

func (s *PollRetentionService) warn(ctx context.Context, now time.Time) (warned, failed int, err error) {
	closedBefore := now.AddDate(0, -PollWarningMonths, 0).Unix()
	due, err := s.polls.ListPollsToWarn(ctx, closedBefore)
	if err != nil {
		return 0, 0, fmt.Errorf("list polls to warn: %w", err)
	}
	for _, poll := range due {
		message, err := s.warningMail(poll, now)
		if err != nil {
			failed++
			continue
		}
		if err := s.mail.Send(ctx, message); err != nil {
			failed++
			continue
		}
		changed, err := s.polls.MarkPollWarned(ctx, poll.ID, now.Unix(), closedBefore)
		if err != nil {
			return warned, failed, fmt.Errorf("mark poll warned: %w", err)
		}
		if changed {
			warned++
		}
	}
	return warned, failed, nil
}

func (s *PollRetentionService) warningMail(poll RetentionPoll, now time.Time) (Mail, error) {
	language := locale.Code(poll.Locale)
	if !locale.Supported(language) {
		language = locale.Default
	}
	path, err := locale.Path(language, "/p/"+poll.Slug)
	if err != nil {
		return Mail{}, err
	}
	// The deletion happens a year after closing, but never sooner than the
	// grace period after this warning.
	deleteAt := time.Unix(poll.ClosedAt, 0).UTC().AddDate(0, PollRetentionMonths, 0)
	if earliest := now.Add(PollWarningGrace); deleteAt.Before(earliest) {
		deleteAt = earliest
	}
	values := map[string]string{
		"title": poll.Title,
		"link":  s.publicURL + path,
		"date":  deleteAt.UTC().Format(time.DateOnly),
	}
	subject, err := s.messages.Translate(language, pollRetentionSubjectID, values)
	if err != nil {
		return Mail{}, err
	}
	body, err := s.messages.Translate(language, pollRetentionBodyID, values)
	if err != nil {
		return Mail{}, err
	}
	return Mail{To: poll.Email, Subject: subject, TextBody: body}, nil
}
