package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxAuditPollTitle keeps an audit detail within its length bound.
const maxAuditPollTitle = 200

var (
	// ErrNilAdminPollRepository identifies missing administrator poll wiring.
	ErrNilAdminPollRepository = errors.New("service: nil admin poll repository")
)

// AdminPollRow is one poll of the administrator list. Creator fields are the
// creator's account data as the account list shows it.
type AdminPollRow struct {
	Poll         Poll
	VoteCount    int
	CreatorEmail string
	CreatorName  string
	CreatorGuest bool
}

// AdminPollPage is one page of polls, newest first, with the total count.
type AdminPollPage struct {
	Polls []AdminPollRow
	Total int
	Page  int
	Size  int
	Pages int
}

// AdminPollRepository lists every poll for administrators.
type AdminPollRepository interface {
	ListAdminPolls(ctx context.Context, limit, offset int) ([]AdminPollRow, int, error)
	FindPollBySlug(context.Context, string) (Poll, []PollOption, error)
	DeletePoll(ctx context.Context, pollID int64) error
	CountVotes(ctx context.Context, pollID int64) (int, error)
}

// AdminPollService lists and deletes any poll for administrators. Every
// deletion is audited.
type AdminPollService struct {
	polls   AdminPollRepository
	users   UserRepository
	auditor AuditRecorder
}

// NewAdminPollService constructs the administrator poll use cases.
func NewAdminPollService(polls AdminPollRepository, users UserRepository, auditor AuditRecorder) (*AdminPollService, error) {
	if polls == nil {
		return nil, ErrNilAdminPollRepository
	}
	if users == nil {
		return nil, ErrNilUserRepository
	}
	return &AdminPollService{polls: polls, users: users, auditor: auditor}, nil
}

// List returns one bounded page of polls, newest first.
func (s *AdminPollService) List(ctx context.Context, page, size int) (AdminPollPage, error) {
	query := AuditQuery{Page: page, Size: size}.Normalize()
	rows, total, err := s.polls.ListAdminPolls(ctx, query.Size, query.Offset())
	if err != nil {
		return AdminPollPage{}, fmt.Errorf("list admin polls: %w", err)
	}
	return AdminPollPage{
		Polls: rows, Total: total, Page: query.Page, Size: query.Size,
		Pages: adminPageCount(total, query.Size),
	}, nil
}

// Delete removes the poll with its votes and records the action: actor, poll
// ID as target, and its title, creator, and vote count as detail.
func (s *AdminPollService) Delete(ctx context.Context, actor AdminActionContext, slug string) error {
	if actor.ActorID <= 0 {
		return ErrInvalidAdminQuery
	}
	normalized, ok := NormalizePollSlug(slug)
	if !ok {
		return ErrPollNotFound
	}
	poll, _, err := s.polls.FindPollBySlug(ctx, normalized)
	if err != nil {
		return err
	}
	votes, err := s.polls.CountVotes(ctx, poll.ID)
	if err != nil {
		return fmt.Errorf("count votes: %w", err)
	}
	if err := s.polls.DeletePoll(ctx, poll.ID); err != nil {
		return err
	}
	if s.auditor != nil {
		title := strings.TrimSpace(poll.Title)
		if utf8.RuneCountInString(title) > maxAuditPollTitle {
			title = string([]rune(title)[:maxAuditPollTitle])
		}
		record := AuditRecord{
			ActorUserID: actor.ActorID,
			Action:      AuditActionPollDeleted,
			TargetType:  "poll",
			TargetID:    strconv.FormatInt(poll.ID, 10),
			Detail:      fmt.Sprintf("%q by account %d with %d votes", title, poll.CreatorID, votes),
			IP:          actor.Origin,
		}
		if user, err := s.users.FindUserByID(ctx, actor.ActorID); err == nil && user.Email != nil {
			record.ActorEmail = *user.Email
		}
		_ = s.auditor.Record(ctx, record)
	}
	return nil
}
