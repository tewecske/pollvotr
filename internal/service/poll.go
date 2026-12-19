package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// PollKindChoice is a poll with text options.
	PollKindChoice = "choice"
	// PollKindDate is a poll with date slots; it arrives with its own issue.
	PollKindDate = "date"

	// PollResultsAlways shows results to every visitor.
	PollResultsAlways = "always"
	// PollResultsAfterVote shows results to voters and the creator.
	PollResultsAfterVote = "after_vote"
	// PollResultsAfterClose shows results once the poll has closed.
	PollResultsAfterClose = "after_close"

	// PollSlugLength is the number of Crockford base32 characters in a slug.
	PollSlugLength = 16
	// MinPollOptions and MaxPollOptions bound a choice poll's options.
	MinPollOptions = 2
	MaxPollOptions = 30

	maxPollTitleLength       = 200
	maxPollDescriptionLength = 2000
	maxPollOptionLength      = 200
	pollSlugAlphabet         = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	pollSlugAttempts         = 5
)

var (
	// ErrInvalidPollTitle identifies an empty or too long poll title.
	ErrInvalidPollTitle = errors.New("service: invalid poll title")
	// ErrInvalidPollDescription identifies a too long poll description.
	ErrInvalidPollDescription = errors.New("service: invalid poll description")
	// ErrInvalidPollOptions identifies a wrong number of options or an option
	// that is empty, too long, or repeated.
	ErrInvalidPollOptions = errors.New("service: invalid poll options")
	// ErrInvalidPollMaxChoices identifies a maximum outside 2 to the number of
	// options, or a maximum on a single select poll.
	ErrInvalidPollMaxChoices = errors.New("service: invalid poll maximum choices")
	// ErrPollNotFound identifies an unknown or malformed poll slug.
	ErrPollNotFound = errors.New("service: poll not found")
	// ErrPollSlugTaken identifies a slug collision in the store.
	ErrPollSlugTaken = errors.New("service: poll slug taken")
)

// Poll is one poll without its options.
type Poll struct {
	ID              int64
	Slug            string
	CreatorID       int64
	Kind            string
	Title           string
	Description     string
	MultiSelect     bool
	MaxChoices      int // 0 means no maximum
	Results         string
	Anonymous       bool
	VoteChange      bool
	SignedInOnly    bool
	Deadline        *int64
	ClosedAt        *int64
	LastActivityAt  int64
	RetentionWarned *int64
	CreatedAt       int64
	UpdatedAt       int64
	Version         int64
}

// Closed reports whether the poll no longer accepts votes at now.
func (p Poll) Closed(now time.Time) bool {
	if p.ClosedAt != nil && *p.ClosedAt <= now.Unix() {
		return true
	}
	return p.Deadline != nil && *p.Deadline <= now.Unix()
}

// PollOption is one choice of a poll.
type PollOption struct {
	ID       int64
	PollID   int64
	Position int
	Label    string
}

// PollInput is the creator's input for a new choice poll.
type PollInput struct {
	Title       string
	Description string
	Options     []string
	MultiSelect bool
	MaxChoices  int
}

// PollSummary is one row of the My polls lists.
type PollSummary struct {
	Poll      Poll
	VoteCount int
	VotedAt   int64 // zero for polls the account only created
	HasVoted  bool
	IsCreator bool
	Closed    bool
}

// MyPolls lists the polls an account created and the polls it voted in.
type MyPolls struct {
	Created []PollSummary
	Voted   []PollSummary
}

// PollRepository persists polls, their options, and votes.
type PollRepository interface {
	// CreatePoll stores the poll and options atomically and returns them with
	// generated fields. A slug collision reports ErrPollSlugTaken.
	CreatePoll(context.Context, Poll, []PollOption) (Poll, []PollOption, error)
	// FindPollBySlug returns the poll and its options ordered by position, or
	// ErrPollNotFound.
	FindPollBySlug(context.Context, string) (Poll, []PollOption, error)
	// FindVote returns the option IDs an account chose, and whether a vote
	// exists.
	FindVote(ctx context.Context, pollID, userID int64) ([]int64, bool, error)
	// SaveVote records or replaces one account's vote and refreshes the poll's
	// last activity. Without allowChange an existing vote reports
	// ErrVoteChangeNotAllowed.
	SaveVote(ctx context.Context, pollID, userID int64, optionIDs []int64, now int64, allowChange bool) error
	// Tally counts votes per option and the number of voters; with names it
	// also lists each option's voters in vote order.
	Tally(ctx context.Context, pollID int64, withNames bool) (PollTally, error)
	ListCreatedPolls(ctx context.Context, userID int64) ([]PollSummary, error)
	ListVotedPolls(ctx context.Context, userID int64) ([]PollSummary, error)
}

// PollTally is the raw count per option.
type PollTally struct {
	Voters  int
	Options map[int64]OptionTally
}

// OptionTally counts one option's votes. Voters holds display names, empty for
// accounts without one.
type OptionTally struct {
	Count  int
	Voters []string
}

// PollService creates polls and lists an account's polls.
type PollService struct {
	polls PollRepository
	now   func() time.Time
}

// NewPollService constructs the poll use cases.
func NewPollService(polls PollRepository) (*PollService, error) {
	if polls == nil {
		return nil, errors.New("service: nil poll repository")
	}
	return &PollService{polls: polls, now: time.Now}, nil
}

// Create validates input and stores a new choice poll owned by creatorID.
func (s *PollService) Create(ctx context.Context, creatorID int64, input PollInput) (Poll, error) {
	if creatorID <= 0 {
		return Poll{}, ErrInvalidUserID
	}
	title := strings.TrimSpace(input.Title)
	if title == "" || utf8.RuneCountInString(title) > maxPollTitleLength {
		return Poll{}, ErrInvalidPollTitle
	}
	description := strings.TrimSpace(input.Description)
	if utf8.RuneCountInString(description) > maxPollDescriptionLength {
		return Poll{}, ErrInvalidPollDescription
	}
	labels, err := normalizePollOptions(input.Options)
	if err != nil {
		return Poll{}, err
	}
	maxChoices := 0
	if input.MultiSelect && input.MaxChoices != 0 {
		if input.MaxChoices < 2 || input.MaxChoices > len(labels) {
			return Poll{}, ErrInvalidPollMaxChoices
		}
		maxChoices = input.MaxChoices
	}
	if !input.MultiSelect && input.MaxChoices != 0 {
		return Poll{}, ErrInvalidPollMaxChoices
	}

	now := s.now().Unix()
	options := make([]PollOption, len(labels))
	for i, label := range labels {
		options[i] = PollOption{Position: i, Label: label}
	}
	for range pollSlugAttempts {
		slug, err := newPollSlug()
		if err != nil {
			return Poll{}, err
		}
		poll := Poll{
			Slug:           slug,
			CreatorID:      creatorID,
			Kind:           PollKindChoice,
			Title:          title,
			Description:    description,
			MultiSelect:    input.MultiSelect,
			MaxChoices:     maxChoices,
			Results:        PollResultsAfterVote,
			VoteChange:     true,
			LastActivityAt: now,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		created, _, err := s.polls.CreatePoll(ctx, poll, options)
		if errors.Is(err, ErrPollSlugTaken) {
			continue
		}
		if err != nil {
			return Poll{}, fmt.Errorf("create poll: %w", err)
		}
		return created, nil
	}
	return Poll{}, fmt.Errorf("create poll: %w", ErrPollSlugTaken)
}

// Mine lists the polls an account created and voted in, newest first.
func (s *PollService) Mine(ctx context.Context, userID int64) (MyPolls, error) {
	if userID <= 0 {
		return MyPolls{}, ErrInvalidUserID
	}
	created, err := s.polls.ListCreatedPolls(ctx, userID)
	if err != nil {
		return MyPolls{}, fmt.Errorf("list created polls: %w", err)
	}
	voted, err := s.polls.ListVotedPolls(ctx, userID)
	if err != nil {
		return MyPolls{}, fmt.Errorf("list voted polls: %w", err)
	}
	now := s.now()
	for i := range created {
		created[i].IsCreator = true
		created[i].Closed = created[i].Poll.Closed(now)
	}
	for i := range voted {
		voted[i].HasVoted = true
		voted[i].Closed = voted[i].Poll.Closed(now)
	}
	return MyPolls{Created: created, Voted: voted}, nil
}

func normalizePollOptions(raw []string) ([]string, error) {
	labels := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, value := range raw {
		label := strings.TrimSpace(value)
		if label == "" {
			continue
		}
		if utf8.RuneCountInString(label) > maxPollOptionLength {
			return nil, ErrInvalidPollOptions
		}
		key := strings.ToLower(label)
		if seen[key] {
			return nil, ErrInvalidPollOptions
		}
		seen[key] = true
		labels = append(labels, label)
	}
	if len(labels) < MinPollOptions || len(labels) > MaxPollOptions {
		return nil, ErrInvalidPollOptions
	}
	return labels, nil
}

// newPollSlug returns 16 random Crockford base32 characters (80 bits).
func newPollSlug() (string, error) {
	random := make([]byte, PollSlugLength)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("poll slug: random source unavailable")
	}
	slug := make([]byte, PollSlugLength)
	for i, value := range random {
		slug[i] = pollSlugAlphabet[value&31]
	}
	return string(slug), nil
}

// NormalizePollSlug canonicalizes a typed slug the way Crockford base32 allows
// (case-insensitive, I and L read as 1, O as 0) and reports whether the result
// is a well-formed slug.
func NormalizePollSlug(raw string) (string, bool) {
	if len(raw) != PollSlugLength {
		return "", false
	}
	slug := []byte(strings.ToUpper(raw))
	for i, c := range slug {
		switch c {
		case 'I', 'L':
			slug[i] = '1'
		case 'O':
			slug[i] = '0'
		}
		if !strings.ContainsRune(pollSlugAlphabet, rune(slug[i])) {
			return "", false
		}
	}
	return string(slug), true
}
