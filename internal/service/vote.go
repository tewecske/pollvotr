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
	Slug      string
	User      User
	OptionIDs []int64
	// Answers are a date poll vote: option ID to AnswerNo, AnswerMaybe, or
	// AnswerYes. A slot left out counts as no.
	Answers     map[int64]int
	DisplayName string
}

// SlotResult is one date poll slot with its counts.
type SlotResult struct {
	Option PollOption
	Yes    int
	Maybe  int
	No     int
	// Best marks the slot with the most yes, then maybe answers, earliest first.
	Best bool
	// Mine is the viewer's answer for the slot.
	Mine int
}

// BallotRow is one voter's answers per slot, in slot order.
type BallotRow struct {
	Name    string
	Answers []int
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
	// MyAnswers are the viewer's date poll answers by option ID.
	MyAnswers map[int64]int
	// Slots and Ballots are the date poll results; Ballots only with names.
	Slots   []SlotResult
	Ballots []BallotRow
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
	if viewer.ID > 0 && poll.Kind == PollKindDate {
		answers, voted, err := s.polls.FindAnswers(ctx, poll.ID, viewer.ID)
		if err != nil {
			return PollView{}, fmt.Errorf("find answers: %w", err)
		}
		view.HasVoted, view.MyAnswers = voted, answers
	} else if viewer.ID > 0 {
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
	if poll.Kind == PollKindDate {
		return s.dateResults(ctx, view)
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

// checkedVote is a validated vote ready to store.
type checkedVote struct {
	poll Poll
	// ids are a choice poll's chosen options.
	ids []int64
	// answers are a date poll's answer for every slot.
	answers map[int64]int
	// name is a display name to store, empty when none needs storing.
	name string
}

// Check validates a vote without writing anything, so callers can reject bad
// input before they create a guest account for it.
func (s *VoteService) Check(ctx context.Context, input VoteInput) error {
	_, err := s.validate(ctx, input)
	return err
}

// Cast validates and records a vote for input.User, replacing an earlier vote
// when the poll allows changes. On a poll that shows names, an account without
// a display name gets the given one.
func (s *VoteService) Cast(ctx context.Context, input VoteInput) error {
	vote, err := s.validate(ctx, input)
	if err != nil {
		return err
	}
	if vote.name != "" {
		user := input.User
		user.DisplayName = &vote.name
		if _, err := s.users.UpdateUser(ctx, user, user.Version); err != nil {
			return fmt.Errorf("store display name: %w", err)
		}
	}
	poll, now := vote.poll, s.now().Unix()
	if poll.Kind == PollKindDate {
		return s.polls.SaveAnswers(ctx, poll.ID, input.User.ID, vote.answers, now, poll.VoteChange)
	}
	return s.polls.SaveVote(ctx, poll.ID, input.User.ID, vote.ids, now, poll.VoteChange)
}

func (s *VoteService) validate(ctx context.Context, input VoteInput) (checkedVote, error) {
	poll, options, err := s.find(ctx, input.Slug)
	if err != nil {
		return checkedVote{}, err
	}
	if poll.Closed(s.now()) {
		return checkedVote{}, ErrPollClosed
	}
	if poll.SignedInOnly && (input.User.ID == 0 || input.User.IsGuest) {
		return checkedVote{}, ErrSignInRequired
	}
	vote := checkedVote{poll: poll}
	known := make(map[int64]bool, len(options))
	for _, option := range options {
		known[option.ID] = true
	}
	if poll.Kind == PollKindDate {
		vote.answers = make(map[int64]int, len(options))
		for id, answer := range input.Answers {
			if !known[id] || answer < AnswerNo || answer > AnswerYes {
				return checkedVote{}, ErrInvalidBallot
			}
		}
		for _, option := range options {
			vote.answers[option.ID] = input.Answers[option.ID]
		}
	} else {
		seen := make(map[int64]bool, len(input.OptionIDs))
		for _, id := range input.OptionIDs {
			if !known[id] {
				return checkedVote{}, ErrInvalidBallot
			}
			if !seen[id] {
				seen[id] = true
				vote.ids = append(vote.ids, id)
			}
		}
		switch {
		case len(vote.ids) == 0:
			return checkedVote{}, ErrInvalidBallot
		case !poll.MultiSelect && len(vote.ids) != 1:
			return checkedVote{}, ErrInvalidBallot
		case poll.MultiSelect && poll.MaxChoices > 0 && len(vote.ids) > poll.MaxChoices:
			return checkedVote{}, ErrTooManyChoices
		}
	}
	if !poll.Anonymous && !hasDisplayName(input.User) {
		vote.name, err = normalizeDisplayName(input.DisplayName)
		if err != nil {
			return checkedVote{}, err
		}
		if vote.name == "" {
			return checkedVote{}, ErrDisplayNameRequired
		}
	}
	if input.User.ID > 0 && !poll.VoteChange {
		if _, voted, err := s.polls.FindVote(ctx, poll.ID, input.User.ID); err != nil {
			return checkedVote{}, fmt.Errorf("find vote: %w", err)
		} else if voted {
			return checkedVote{}, ErrVoteChangeNotAllowed
		}
	}
	return vote, nil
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

// dateResults fills the slot counts, the best slot, and (with names) the voter
// by slot rows of a date poll view.
func (s *VoteService) dateResults(ctx context.Context, view PollView) (PollView, error) {
	tally, err := s.polls.TallyAnswers(ctx, view.Poll.ID, view.ShowNames)
	if err != nil {
		return PollView{}, fmt.Errorf("tally answers: %w", err)
	}
	view.Voters = tally.Voters
	view.Slots = make([]SlotResult, len(view.Options))
	best := bestSlot(view.Options, tally.Options)
	for i, option := range view.Options {
		counted := tally.Options[option.ID]
		view.Slots[i] = SlotResult{
			Option: option, Yes: counted.Yes, Maybe: counted.Maybe,
			// A voter has no answer for a slot added after their vote: that is no.
			No:   tally.Voters - counted.Yes - counted.Maybe,
			Best: i == best, Mine: view.MyAnswers[option.ID],
		}
	}
	for _, ballot := range tally.Ballots {
		row := BallotRow{Name: ballot.Name, Answers: make([]int, len(view.Options))}
		for i, option := range view.Options {
			row.Answers[i] = ballot.Answers[option.ID]
		}
		view.Ballots = append(view.Ballots, row)
	}
	return view, nil
}
