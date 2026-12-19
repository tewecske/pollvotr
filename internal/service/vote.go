package service

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrPollClosed identifies a vote on a closed poll.
	ErrPollClosed = errors.New("service: poll closed")
	// ErrInvalidBallot identifies a vote with no, unknown, or too many options
	// for the poll's selection mode.
	ErrInvalidBallot = errors.New("service: invalid ballot")
	// ErrTooManyChoices identifies a multiple select vote above the maximum.
	ErrTooManyChoices = errors.New("service: too many choices")
	// ErrDisplayNameRequired identifies a vote on a poll that shows names from
	// an account that has no display name and gave none.
	ErrDisplayNameRequired = errors.New("service: display name required")
	// ErrVoteChangeNotAllowed identifies a second vote on a poll that does not
	// allow changing votes.
	ErrVoteChangeNotAllowed = errors.New("service: vote change not allowed")
	// ErrSignInRequired identifies a vote from a guest or visitor on a poll
	// that only signed-in accounts may vote in.
	ErrSignInRequired = errors.New("service: sign in required to vote")
)

// VoteInput is one account's vote.
type VoteInput struct {
	Slug        string
	User        User
	OptionIDs   []int64
	DisplayName string
}

// OptionResult is one option with its tally.
type OptionResult struct {
	Option  PollOption
	Count   int
	Percent int
	Voters  []string
	Chosen  bool
}

// PollView is everything a poll page shows to one viewer.
type PollView struct {
	Poll      Poll
	Options   []PollOption
	IsCreator bool
	Closed    bool
	HasVoted  bool
	// MyChoices are the option IDs the viewer chose.
	MyChoices []int64
	// CanVote is true while the poll is open and the viewer may submit the
	// form (a first vote, or a change when the poll allows it).
	CanVote bool
	// NeedsSignIn is true when the poll is for signed-in accounts only and the
	// viewer is a guest or a visitor.
	NeedsSignIn bool
	// NeedsName is true when the vote form must ask for a display name.
	NeedsName bool
	// ShowNames is true when voter names are listed.
	ShowNames bool
	// ShowResults is true when the viewer may see the results.
	ShowResults bool
	Voters      int
	Results     []OptionResult
}

// VoteService records votes and builds poll pages with their results.
type VoteService struct {
	polls PollRepository
	users UserRepository
	now   func() time.Time
}

// NewVoteService constructs the vote use cases.
func NewVoteService(polls PollRepository, users UserRepository) (*VoteService, error) {
	if polls == nil {
		return nil, errors.New("service: nil poll repository")
	}
	if users == nil {
		return nil, ErrNilUserRepository
	}
	return &VoteService{polls: polls, users: users, now: time.Now}, nil
}

// View builds the poll page for viewer; a zero viewer ID is a visitor without
// an account. Unknown or malformed slugs report ErrPollNotFound.
func (s *VoteService) View(ctx context.Context, slug string, viewer User) (PollView, error) {
	poll, options, err := s.find(ctx, slug)
	if err != nil {
		return PollView{}, err
	}
	view := PollView{
		Poll:      poll,
		Options:   options,
		IsCreator: viewer.ID > 0 && viewer.ID == poll.CreatorID,
		Closed:    poll.Closed(s.now()),
		ShowNames: !poll.Anonymous,
	}
	if viewer.ID > 0 {
		choices, voted, err := s.polls.FindVote(ctx, poll.ID, viewer.ID)
		if err != nil {
			return PollView{}, fmt.Errorf("find vote: %w", err)
		}
		view.HasVoted, view.MyChoices = voted, choices
	}
	view.NeedsSignIn = poll.SignedInOnly && (viewer.ID == 0 || viewer.IsGuest)
	view.CanVote = !view.Closed && !view.NeedsSignIn && (!view.HasVoted || poll.VoteChange)
	view.NeedsName = view.ShowNames && viewer.ID > 0 && !hasDisplayName(viewer)
	// A visitor without an account is asked too: submitting creates the guest.
	if viewer.ID == 0 {
		view.NeedsName = view.ShowNames
	}
	view.ShowResults = view.IsCreator ||
		poll.Results == PollResultsAlways ||
		(poll.Results == PollResultsAfterVote && view.HasVoted) ||
		(poll.Results == PollResultsAfterClose && view.Closed)
	if !view.ShowResults {
		return view, nil
	}
	tally, err := s.polls.Tally(ctx, poll.ID, view.ShowNames)
	if err != nil {
		return PollView{}, fmt.Errorf("tally votes: %w", err)
	}
	chosen := make(map[int64]bool, len(view.MyChoices))
	for _, id := range view.MyChoices {
		chosen[id] = true
	}
	view.Voters = tally.Voters
	view.Results = make([]OptionResult, len(options))
	for i, option := range options {
		counted := tally.Options[option.ID]
		percent := 0
		if tally.Voters > 0 {
			percent = (counted.Count*100 + tally.Voters/2) / tally.Voters
		}
		view.Results[i] = OptionResult{Option: option, Count: counted.Count, Percent: percent, Voters: counted.Voters, Chosen: chosen[option.ID]}
	}
	return view, nil
}

// Check validates a vote without writing anything, so callers can reject bad
// input before they create a guest account for it.
func (s *VoteService) Check(ctx context.Context, input VoteInput) error {
	_, _, _, err := s.validate(ctx, input)
	return err
}

// Cast validates and records a vote for input.User, replacing an earlier vote
// when the poll allows changes. On a poll that shows names, an account without
// a display name gets the given one.
func (s *VoteService) Cast(ctx context.Context, input VoteInput) error {
	poll, ids, name, err := s.validate(ctx, input)
	if err != nil {
		return err
	}
	if name != "" {
		user := input.User
		user.DisplayName = &name
		if _, err := s.users.UpdateUser(ctx, user, user.Version); err != nil {
			return fmt.Errorf("store display name: %w", err)
		}
	}
	if err := s.polls.SaveVote(ctx, poll.ID, input.User.ID, ids, s.now().Unix(), poll.VoteChange); err != nil {
		return err
	}
	return nil
}

// validate returns the poll, the deduplicated option IDs, and a display name
// to store (empty when none needs storing).
func (s *VoteService) validate(ctx context.Context, input VoteInput) (Poll, []int64, string, error) {
	poll, options, err := s.find(ctx, input.Slug)
	if err != nil {
		return Poll{}, nil, "", err
	}
	if poll.Closed(s.now()) {
		return Poll{}, nil, "", ErrPollClosed
	}
	if poll.SignedInOnly && (input.User.ID == 0 || input.User.IsGuest) {
		return Poll{}, nil, "", ErrSignInRequired
	}
	known := make(map[int64]bool, len(options))
	for _, option := range options {
		known[option.ID] = true
	}
	ids := make([]int64, 0, len(input.OptionIDs))
	seen := make(map[int64]bool, len(input.OptionIDs))
	for _, id := range input.OptionIDs {
		if !known[id] {
			return Poll{}, nil, "", ErrInvalidBallot
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	switch {
	case len(ids) == 0:
		return Poll{}, nil, "", ErrInvalidBallot
	case !poll.MultiSelect && len(ids) != 1:
		return Poll{}, nil, "", ErrInvalidBallot
	case poll.MultiSelect && poll.MaxChoices > 0 && len(ids) > poll.MaxChoices:
		return Poll{}, nil, "", ErrTooManyChoices
	}
	name := ""
	if !poll.Anonymous && !hasDisplayName(input.User) {
		name, err = normalizeDisplayName(input.DisplayName)
		if err != nil {
			return Poll{}, nil, "", err
		}
		if name == "" {
			return Poll{}, nil, "", ErrDisplayNameRequired
		}
	}
	if input.User.ID > 0 && !poll.VoteChange {
		if _, voted, err := s.polls.FindVote(ctx, poll.ID, input.User.ID); err != nil {
			return Poll{}, nil, "", fmt.Errorf("find vote: %w", err)
		} else if voted {
			return Poll{}, nil, "", ErrVoteChangeNotAllowed
		}
	}
	return poll, ids, name, nil
}

func (s *VoteService) find(ctx context.Context, slug string) (Poll, []PollOption, error) {
	normalized, ok := NormalizePollSlug(slug)
	if !ok {
		return Poll{}, nil, ErrPollNotFound
	}
	return s.polls.FindPollBySlug(ctx, normalized)
}

func hasDisplayName(user User) bool {
	return user.DisplayName != nil && *user.DisplayName != ""
}
