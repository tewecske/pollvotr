package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

var (
	// ErrRemovalNeedsConfirmation identifies an edit that removes options with
	// votes without the creator's confirmation. The error is a
	// RemovalConfirmationError that lists them.
	ErrRemovalNeedsConfirmation = errors.New("service: removal needs confirmation")
	// ErrMultiVoteExists identifies a switch to single select while a vote has
	// more than one option.
	ErrMultiVoteExists = errors.New("service: a vote has several options")
)

// RemovedOption is one option or slot an edit removes, with the votes
// (answers) that go with it.
type RemovedOption struct {
	Label string
	Votes int
}

// RemovalConfirmationError lists the removals with votes that need a
// confirmation before an edit applies.
type RemovalConfirmationError struct {
	Removed []RemovedOption
}

func (e RemovalConfirmationError) Error() string { return ErrRemovalNeedsConfirmation.Error() }

func (e RemovalConfirmationError) Unwrap() error { return ErrRemovalNeedsConfirmation }

// OptionEdit is one row of the edit form. A row with an ID keeps or changes
// that option; an empty row with an ID removes it; a row without an ID adds
// one. Choice polls read Label, date polls read Slot.
type OptionEdit struct {
	ID    int64
	Label string
	Slot  SlotInput
}

// PollEdit is the creator's input for editing a poll's content. Options lists
// every row of the form in display order: an existing option missing from it is
// removed. A date poll keeps its time zone.
type PollEdit struct {
	Title       string
	Description string
	MultiSelect bool
	MaxChoices  int
	Options     []OptionEdit
	// ConfirmRemoval accepts the removal of options that have votes.
	ConfirmRemoval bool
}

// OptionChange is the option work of one edit. Positions are final: Update and
// Add carry the new position of every kept option.
type OptionChange struct {
	Remove []int64
	Update []PollOption
	Add    []PollOption
	// RequireSingle refuses the edit when a vote has several options left.
	RequireSingle bool
}

// Edit changes a poll's title, description, options, and for choice polls the
// selection mode. Removing an option deletes its votes' answers, so options
// with votes need ConfirmRemoval; otherwise the call reports a
// RemovalConfirmationError. Writes against a stale revision report the
// ClassifyStaleWrite outcome.
func (s *PollService) Edit(ctx context.Context, userID int64, slug string, input PollEdit, expectedVersion int64) (Poll, error) {
	poll, existing, err := s.creatorPollWithOptions(ctx, userID, slug)
	if err != nil {
		return Poll{}, err
	}
	title, description, err := normalizePollText(input.Title, input.Description)
	if err != nil {
		return Poll{}, err
	}
	known := make(map[int64]PollOption, len(existing))
	for _, option := range existing {
		known[option.ID] = option
	}
	var kept []PollOption
	if poll.Kind == PollKindDate {
		kept, err = keptSlots(input.Options, known)
	} else {
		kept, err = keptChoices(input.Options, known)
	}
	if err != nil {
		return Poll{}, err
	}

	multiSelect, maxChoices := false, 0
	if poll.Kind == PollKindChoice {
		multiSelect = input.MultiSelect
		if multiSelect && input.MaxChoices != 0 {
			if input.MaxChoices < 2 || input.MaxChoices > len(kept) {
				return Poll{}, ErrInvalidPollMaxChoices
			}
			maxChoices = input.MaxChoices
		}
		if !multiSelect && input.MaxChoices != 0 {
			return Poll{}, ErrInvalidPollMaxChoices
		}
	}

	change := OptionChange{RequireSingle: poll.Kind == PollKindChoice && poll.MultiSelect && !multiSelect}
	keptIDs := make(map[int64]bool, len(kept))
	for _, option := range kept {
		if option.ID == 0 {
			change.Add = append(change.Add, option)
			continue
		}
		keptIDs[option.ID] = true
		change.Update = append(change.Update, option)
	}
	var removed []PollOption
	for _, option := range existing {
		if !keptIDs[option.ID] {
			removed = append(removed, option)
			change.Remove = append(change.Remove, option.ID)
		}
	}
	if len(removed) > 0 && !input.ConfirmRemoval {
		if err := s.removalNeedsConfirmation(ctx, poll, removed); err != nil {
			return Poll{}, err
		}
	}

	now := s.now().Unix()
	poll.Title, poll.Description = title, description
	poll.MultiSelect, poll.MaxChoices = multiSelect, maxChoices
	poll.LastActivityAt, poll.UpdatedAt = now, now
	updated, err := s.polls.UpdatePollContent(ctx, poll, expectedVersion, change)
	if err != nil {
		return Poll{}, fmt.Errorf("edit poll: %w", err)
	}
	return updated, nil
}

// removalNeedsConfirmation reports the removals that carry votes as a
// RemovalConfirmationError, or nil when none do.
func (s *PollService) removalNeedsConfirmation(ctx context.Context, poll Poll, removed []PollOption) error {
	counts := map[int64]int{}
	if poll.Kind == PollKindDate {
		tally, err := s.polls.TallyAnswers(ctx, poll.ID, false)
		if err != nil {
			return fmt.Errorf("tally answers: %w", err)
		}
		for id, slot := range tally.Options {
			counts[id] = slot.Yes + slot.Maybe + slot.No
		}
	} else {
		tally, err := s.polls.Tally(ctx, poll.ID, false)
		if err != nil {
			return fmt.Errorf("tally votes: %w", err)
		}
		for id, option := range tally.Options {
			counts[id] = option.Count
		}
	}
	var confirmation RemovalConfirmationError
	for _, option := range removed {
		if counts[option.ID] == 0 {
			continue
		}
		label := option.Label
		if poll.Kind == PollKindDate {
			label = slotLabel(option)
		}
		confirmation.Removed = append(confirmation.Removed, RemovedOption{Label: label, Votes: counts[option.ID]})
	}
	if len(confirmation.Removed) == 0 {
		return nil
	}
	return confirmation
}

// editRefs rejects an unknown or repeated option ID.
func editRefs(rows []OptionEdit, known map[int64]PollOption) error {
	seen := make(map[int64]bool, len(rows))
	for _, row := range rows {
		if row.ID == 0 {
			continue
		}
		if _, ok := known[row.ID]; !ok || seen[row.ID] {
			return ErrInvalidPollOptions
		}
		seen[row.ID] = true
	}
	return nil
}

// keptChoices validates the labels of an edited choice poll and returns the
// options to keep or add in their new order.
func keptChoices(rows []OptionEdit, known map[int64]PollOption) ([]PollOption, error) {
	if err := editRefs(rows, known); err != nil {
		return nil, err
	}
	var kept []PollOption
	seen := map[string]bool{}
	for _, row := range rows {
		label := strings.TrimSpace(row.Label)
		if label == "" {
			continue
		}
		if utf8.RuneCountInString(label) > maxPollOptionLength || seen[strings.ToLower(label)] {
			return nil, ErrInvalidPollOptions
		}
		seen[strings.ToLower(label)] = true
		kept = append(kept, PollOption{ID: row.ID, PollID: known[row.ID].PollID, Label: label, Position: len(kept)})
	}
	if len(kept) < MinPollOptions || len(kept) > MaxPollOptions {
		return nil, ErrInvalidPollOptions
	}
	return kept, nil
}

// keptSlots validates the slots of an edited date poll and returns the slots
// to keep or add, ordered by date and time.
func keptSlots(rows []OptionEdit, known map[int64]PollOption) ([]PollOption, error) {
	if err := editRefs(rows, known); err != nil {
		return nil, err
	}
	var kept []PollOption
	seen := map[PollOption]bool{}
	for _, row := range rows {
		slot, skip, err := parseSlot(row.Slot)
		if err != nil {
			return nil, err
		}
		if skip {
			continue
		}
		if seen[slot] {
			return nil, ErrInvalidPollSlots
		}
		seen[slot] = true
		slot.ID, slot.PollID = row.ID, known[row.ID].PollID
		kept = append(kept, slot)
	}
	if len(kept) < MinPollSlots || len(kept) > MaxPollSlots {
		return nil, ErrInvalidPollSlots
	}
	sortSlots(kept)
	return kept, nil
}

// Delete removes a poll with its options and votes. Only the creator may.
func (s *PollService) Delete(ctx context.Context, userID int64, slug string) error {
	poll, err := s.creatorPoll(ctx, userID, slug)
	if err != nil {
		return err
	}
	if err := s.polls.DeletePoll(ctx, poll.ID); err != nil {
		return fmt.Errorf("delete poll: %w", err)
	}
	return nil
}

// Options returns a poll's options for its creator's edit form.
func (s *PollService) Options(ctx context.Context, userID int64, slug string) (Poll, []PollOption, error) {
	return s.creatorPollWithOptions(ctx, userID, slug)
}
