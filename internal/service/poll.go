package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// PollKindChoice is a poll with text options.
	PollKindChoice = "choice"
	// PollKindDate is a poll with date slots answered yes, maybe, or no.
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

	// PollCreationAction is the rate limit action of poll creation.
	PollCreationAction = "poll.create"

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
	// ErrInvalidPollSlots identifies a wrong number of date slots or a slot
	// that is malformed or repeated.
	ErrInvalidPollSlots = errors.New("service: invalid poll slots")
	// ErrInvalidPollTimeZone identifies a time zone that is not an IANA name.
	ErrInvalidPollTimeZone = errors.New("service: invalid poll time zone")
	// ErrPollNotFound identifies an unknown or malformed poll slug.
	ErrPollNotFound = errors.New("service: poll not found")
	// ErrPollSlugTaken identifies a slug collision in the store.
	ErrPollSlugTaken = errors.New("service: poll slug taken")
	// ErrInvalidPollSettings identifies an unknown results visibility.
	ErrInvalidPollSettings = errors.New("service: invalid poll settings")
	// ErrInvalidPollDeadline identifies a new deadline that is not in the future.
	ErrInvalidPollDeadline = errors.New("service: invalid poll deadline")
	// ErrNotPollCreator identifies a creator-only action by another account.
	ErrNotPollCreator = errors.New("service: not the poll creator")
	// ErrPollNotClosed identifies a reopen of a poll that is open.
	ErrPollNotClosed = errors.New("service: poll not closed")
	// ErrReopenNeedsDeadline identifies a reopen of a poll whose deadline has
	// passed without a new deadline (or an explicit "no deadline").
	ErrReopenNeedsDeadline = errors.New("service: reopen needs a new deadline")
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
	MaxChoices      int    // 0 means no maximum
	TimeZone        string // IANA name, date polls only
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

// PollOption is one choice of a choice poll or one slot of a date poll. A slot
// is a local date (YYYY-MM-DD) with an optional start and end time (HH:MM) in
// the poll's time zone; no start time means all day.
type PollOption struct {
	ID       int64
	PollID   int64
	Position int
	Label    string
	SlotDate string
	StartsAt string
	EndsAt   string
}

// PollSettings are the creator options a poll has from creation on and that
// the creator can change later.
type PollSettings struct {
	// Results is one of the PollResults constants.
	Results      string
	Anonymous    bool
	VoteChange   bool
	SignedInOnly bool
	// Deadline is a Unix time in the future, or nil for none.
	Deadline *int64
}

// DefaultPollSettings returns the design's defaults: results after voting,
// names shown, vote changes allowed, anyone with the link, no deadline.
func DefaultPollSettings() PollSettings {
	return PollSettings{Results: PollResultsAfterVote, VoteChange: true}
}

// ReopenInput is the creator's input for reopening a closed poll. A poll whose
// deadline has passed needs ReplaceDeadline: Deadline is then the new deadline
// or nil for none. Otherwise the existing deadline stays unless replaced.
type ReopenInput struct {
	ReplaceDeadline bool
	Deadline        *int64
}

// PollInput is the creator's input for a new poll. A date poll sets Kind to
// PollKindDate and uses TimeZone and Slots instead of Options.
type PollInput struct {
	Kind        string
	TimeZone    string
	Slots       []SlotInput
	Settings    PollSettings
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
	// FindAnswers returns a date poll vote as option ID to answer (0 no, 1
	// maybe, 2 yes), and whether a vote exists.
	FindAnswers(ctx context.Context, pollID, userID int64) (map[int64]int, bool, error)
	// SaveAnswers records or replaces one account's date poll vote; it
	// follows SaveVote's rules.
	SaveAnswers(ctx context.Context, pollID, userID int64, answers map[int64]int, now int64, allowChange bool) error
	// TallyAnswers counts yes, maybe, and no per slot; with names it also
	// lists every voter's answers in vote order.
	TallyAnswers(ctx context.Context, pollID int64, withNames bool) (DateTally, error)
	ListCreatedPolls(ctx context.Context, userID int64) ([]PollSummary, error)
	ListVotedPolls(ctx context.Context, userID int64) ([]PollSummary, error)
	// UpdatePollSettings writes the creator options, closed_at, last activity,
	// and retention warning of poll when expectedVersion is current and returns
	// the stored poll. A stale revision or vanished poll reports the
	// ClassifyStaleWrite outcome.
	UpdatePollSettings(ctx context.Context, poll Poll, expectedVersion int64) (Poll, error)
	// UpdatePollContent writes the title, description, selection mode, and
	// last activity of poll and applies the option changes in one transaction
	// when expectedVersion is current. A stale revision or vanished poll
	// reports the ClassifyStaleWrite outcome; change.RequireSingle with a vote
	// of several options left reports ErrMultiVoteExists.
	UpdatePollContent(ctx context.Context, poll Poll, expectedVersion int64, change OptionChange) (Poll, error)
	// DeletePoll removes a poll with its options and votes, or reports
	// ErrPollNotFound.
	DeletePoll(ctx context.Context, pollID int64) error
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
	polls   PollRepository
	limiter *RateLimiter
	now     func() time.Time
}

// NewPollService constructs the poll use cases.
func NewPollService(polls PollRepository) (*PollService, error) {
	if polls == nil {
		return nil, errors.New("service: nil poll repository")
	}
	return &PollService{polls: polls, now: time.Now}, nil
}

// Create validates input and stores a new choice or date poll owned by creatorID.
func (s *PollService) Create(ctx context.Context, creatorID int64, input PollInput) (Poll, error) {
	if creatorID <= 0 {
		return Poll{}, ErrInvalidUserID
	}
	title, description, err := normalizePollText(input.Title, input.Description)
	if err != nil {
		return Poll{}, err
	}
	kind, multiSelect, maxChoices, timeZone := PollKindChoice, input.MultiSelect, 0, ""
	var options []PollOption
	if input.Kind == PollKindDate {
		kind, multiSelect = PollKindDate, false
		var err error
		if timeZone, options, err = dateOptions(input.TimeZone, input.Slots); err != nil {
			return Poll{}, err
		}
	} else {
		labels, err := normalizePollOptions(input.Options)
		if err != nil {
			return Poll{}, err
		}
		if input.MultiSelect && input.MaxChoices != 0 {
			if input.MaxChoices < 2 || input.MaxChoices > len(labels) {
				return Poll{}, ErrInvalidPollMaxChoices
			}
			maxChoices = input.MaxChoices
		}
		if !input.MultiSelect && input.MaxChoices != 0 {
			return Poll{}, ErrInvalidPollMaxChoices
		}
		options = make([]PollOption, len(labels))
		for i, label := range labels {
			options[i] = PollOption{Position: i, Label: label}
		}
	}

	now := s.now().Unix()
	if err := validatePollSettings(input.Settings, nil, now); err != nil {
		return Poll{}, err
	}
	if err := s.allowCreation(creatorID); err != nil {
		return Poll{}, err
	}
	for range pollSlugAttempts {
		slug, err := newPollSlug()
		if err != nil {
			return Poll{}, err
		}
		poll := Poll{
			Slug:           slug,
			CreatorID:      creatorID,
			Kind:           kind,
			Title:          title,
			Description:    description,
			MultiSelect:    multiSelect,
			MaxChoices:     maxChoices,
			Results:        input.Settings.Results,
			Anonymous:      input.Settings.Anonymous,
			VoteChange:     input.Settings.VoteChange,
			SignedInOnly:   input.Settings.SignedInOnly,
			Deadline:       input.Settings.Deadline,
			TimeZone:       timeZone,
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

// normalizePollText trims and checks a poll's title and description.
func normalizePollText(rawTitle, rawDescription string) (string, string, error) {
	title := strings.TrimSpace(rawTitle)
	if title == "" || utf8.RuneCountInString(title) > maxPollTitleLength {
		return "", "", ErrInvalidPollTitle
	}
	description := strings.TrimSpace(rawDescription)
	if utf8.RuneCountInString(description) > maxPollDescriptionLength {
		return "", "", ErrInvalidPollDescription
	}
	return title, description, nil
}

// SetCreationLimiter budgets poll creation per account. Without one, creation
// is not limited.
func (s *PollService) SetCreationLimiter(limiter *RateLimiter) {
	s.limiter = limiter
}

// allowCreation spends one creation attempt of the account.
func (s *PollService) allowCreation(creatorID int64) error {
	if s.limiter == nil {
		return nil
	}
	decision, err := s.limiter.Allow(PollCreationAction, strconv.FormatInt(creatorID, 10))
	if err != nil {
		return fmt.Errorf("allow poll creation: %w", err)
	}
	if !decision.Allowed {
		return RateLimitError{RetryAfter: decision.RetryAfter}
	}
	return nil
}

// Settings returns a poll for its creator's settings page.
func (s *PollService) Settings(ctx context.Context, userID int64, slug string) (Poll, error) {
	return s.creatorPoll(ctx, userID, slug)
}

// UpdateSettings changes the creator options of a poll. A deadline unchanged
// from the stored one may lie in the past; a new one must not. Writes against
// a stale revision report the ClassifyStaleWrite outcome.
func (s *PollService) UpdateSettings(ctx context.Context, userID int64, slug string, settings PollSettings, expectedVersion int64) (Poll, error) {
	poll, err := s.creatorPoll(ctx, userID, slug)
	if err != nil {
		return Poll{}, err
	}
	now := s.now().Unix()
	if err := validatePollSettings(settings, poll.Deadline, now); err != nil {
		return Poll{}, err
	}
	poll.Results, poll.Anonymous, poll.VoteChange = settings.Results, settings.Anonymous, settings.VoteChange
	poll.SignedInOnly, poll.Deadline = settings.SignedInOnly, settings.Deadline
	poll.LastActivityAt, poll.UpdatedAt = now, now
	if !poll.Closed(s.now()) {
		// Extending an expired deadline reopens the poll: cancel the warning.
		poll.RetentionWarned = nil
	}
	updated, err := s.polls.UpdatePollSettings(ctx, poll, expectedVersion)
	if err != nil {
		return Poll{}, fmt.Errorf("update poll settings: %w", err)
	}
	return updated, nil
}

// Close ends voting now. Closing a closed poll does nothing.
func (s *PollService) Close(ctx context.Context, userID int64, slug string) error {
	poll, err := s.creatorPoll(ctx, userID, slug)
	if err != nil {
		return err
	}
	now := s.now()
	if poll.Closed(now) {
		return nil
	}
	closedAt := now.Unix()
	poll.ClosedAt = &closedAt
	poll.LastActivityAt, poll.UpdatedAt = closedAt, closedAt
	if _, err := s.polls.UpdatePollSettings(ctx, poll, poll.Version); err != nil {
		return fmt.Errorf("close poll: %w", err)
	}
	return nil
}

// Reopen lets a closed poll accept votes again and resets its retention
// warning. When the deadline has passed, the input must carry a new deadline
// or an explicit none.
func (s *PollService) Reopen(ctx context.Context, userID int64, slug string, input ReopenInput) error {
	poll, err := s.creatorPoll(ctx, userID, slug)
	if err != nil {
		return err
	}
	now := s.now().Unix()
	if !poll.Closed(s.now()) {
		return ErrPollNotClosed
	}
	deadlinePassed := poll.Deadline != nil && *poll.Deadline <= now
	if deadlinePassed && !input.ReplaceDeadline {
		return ErrReopenNeedsDeadline
	}
	if input.ReplaceDeadline {
		if input.Deadline != nil && *input.Deadline <= now {
			return ErrInvalidPollDeadline
		}
		poll.Deadline = input.Deadline
	}
	poll.ClosedAt, poll.RetentionWarned = nil, nil
	poll.LastActivityAt, poll.UpdatedAt = now, now
	if _, err := s.polls.UpdatePollSettings(ctx, poll, poll.Version); err != nil {
		return fmt.Errorf("reopen poll: %w", err)
	}
	return nil
}

func (s *PollService) creatorPoll(ctx context.Context, userID int64, slug string) (Poll, error) {
	poll, _, err := s.creatorPollWithOptions(ctx, userID, slug)
	return poll, err
}

func (s *PollService) creatorPollWithOptions(ctx context.Context, userID int64, slug string) (Poll, []PollOption, error) {
	if userID <= 0 {
		return Poll{}, nil, ErrInvalidUserID
	}
	normalized, ok := NormalizePollSlug(slug)
	if !ok {
		return Poll{}, nil, ErrPollNotFound
	}
	poll, options, err := s.polls.FindPollBySlug(ctx, normalized)
	if err != nil {
		return Poll{}, nil, err
	}
	if poll.CreatorID != userID {
		return Poll{}, nil, ErrNotPollCreator
	}
	return poll, options, nil
}

// validatePollSettings checks the results visibility and that a deadline is
// either the stored one or in the future.
func validatePollSettings(settings PollSettings, stored *int64, now int64) error {
	switch settings.Results {
	case PollResultsAlways, PollResultsAfterVote, PollResultsAfterClose:
	default:
		return ErrInvalidPollSettings
	}
	if settings.Deadline != nil && *settings.Deadline <= now && (stored == nil || *stored != *settings.Deadline) {
		return ErrInvalidPollDeadline
	}
	return nil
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
