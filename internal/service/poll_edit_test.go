package service

import (
	"context"
	"errors"
	"sort"
	"testing"
	"time"
)

func (m *pollMemory) UpdatePollContent(_ context.Context, poll Poll, expectedVersion int64, change OptionChange) (Poll, error) {
	var slug string
	for key, stored := range m.polls {
		if stored.ID == poll.ID {
			slug = key
		}
	}
	stored, ok := m.polls[slug]
	if !ok {
		return Poll{}, ClassifyStaleWrite(true)
	}
	if stored.Version != expectedVersion {
		return Poll{}, ClassifyStaleWrite(false)
	}
	removed := map[int64]bool{}
	for _, id := range change.Remove {
		removed[id] = true
	}
	for key, ids := range m.votes {
		if key[0] != poll.ID {
			continue
		}
		var left []int64
		for _, id := range ids {
			if !removed[id] {
				left = append(left, id)
			}
		}
		if len(left) == 0 {
			delete(m.votes, key)
			delete(m.answers, key)
			continue
		}
		if change.RequireSingle && len(left) > 1 {
			return Poll{}, ErrMultiVoteExists
		}
		m.votes[key] = left
		for id := range m.answers[key] {
			if removed[id] {
				delete(m.answers[key], id)
			}
		}
	}
	options := append([]PollOption(nil), change.Update...)
	for _, option := range change.Add {
		option.ID, option.PollID = m.nextID, poll.ID
		m.nextID++
		options = append(options, option)
	}
	sort.Slice(options, func(i, j int) bool { return options[i].Position < options[j].Position })
	m.options[poll.ID] = options
	poll.Version = stored.Version + 1
	m.polls[slug] = poll
	return poll, nil
}

func (m *pollMemory) DeletePoll(_ context.Context, pollID int64) error {
	for slug, poll := range m.polls {
		if poll.ID == pollID {
			delete(m.polls, slug)
			delete(m.options, pollID)
			return nil
		}
	}
	return ErrPollNotFound
}

// editRows turns the stored options into unchanged edit rows.
func editRows(options []PollOption) []OptionEdit {
	rows := make([]OptionEdit, len(options))
	for i, option := range options {
		rows[i] = OptionEdit{ID: option.ID, Label: option.Label, Slot: SlotInput{Date: option.SlotDate, Start: option.StartsAt, End: option.EndsAt}}
	}
	return rows
}

func editFixture(t *testing.T, mutate func(*PollInput)) (*PollService, *VoteService, *pollMemory, Poll, []PollOption) {
	t.Helper()
	return optionsFixture(t, mutate)
}

func TestEditChoicePollTextAndOptions(t *testing.T) {
	polls, _, repo, poll, options := editFixture(t, nil)
	rows := editRows(options)
	rows[0].Label = "Burger"
	rows = append(rows, OptionEdit{Label: "Salad"})
	updated, err := polls.Edit(context.Background(), 1, poll.Slug, PollEdit{Title: " New title ", Description: "More", Options: rows}, poll.Version)
	if err != nil {
		t.Fatalf("Edit() error = %v", err)
	}
	if updated.Title != "New title" || updated.Description != "More" || updated.Version != poll.Version+1 {
		t.Fatalf("updated = %+v, want new text and bumped version", updated)
	}
	got := repo.options[poll.ID]
	if len(got) != 4 || got[0].Label != "Burger" || got[0].ID != options[0].ID || got[3].Label != "Salad" || got[3].ID == 0 {
		t.Fatalf("options = %+v, want Burger kept by ID and Salad added", got)
	}
}

func TestEditRefusesOtherAccountAndStaleVersion(t *testing.T) {
	polls, _, _, poll, options := editFixture(t, nil)
	input := PollEdit{Title: "T", Options: editRows(options)}
	if _, err := polls.Edit(context.Background(), 2, poll.Slug, input, poll.Version); !errors.Is(err, ErrNotPollCreator) {
		t.Fatalf("other account error = %v, want ErrNotPollCreator", err)
	}
	if _, err := polls.Edit(context.Background(), 1, "7XK2M9QRT4VW8B3N", input, poll.Version); !errors.Is(err, ErrPollNotFound) {
		t.Fatalf("unknown slug error = %v, want ErrPollNotFound", err)
	}
	if _, err := polls.Edit(context.Background(), 1, poll.Slug, input, poll.Version+5); !IsWriteConflict(err) {
		t.Fatalf("stale version error = %v, want a write conflict", err)
	}
}

func TestEditValidation(t *testing.T) {
	polls, _, _, poll, options := editFixture(t, nil)
	cases := map[string]struct {
		edit func(*PollEdit)
		want error
	}{
		"empty title":      {func(e *PollEdit) { e.Title = " " }, ErrInvalidPollTitle},
		"long description": {func(e *PollEdit) { e.Description = string(make([]rune, 2001)) }, ErrInvalidPollDescription},
		"one option left":  {func(e *PollEdit) { e.Options = e.Options[:1] }, ErrInvalidPollOptions},
		"duplicate label":  {func(e *PollEdit) { e.Options[1].Label = e.Options[0].Label }, ErrInvalidPollOptions},
		"unknown id":       {func(e *PollEdit) { e.Options[0].ID = 999 }, ErrInvalidPollOptions},
		"repeated id":      {func(e *PollEdit) { e.Options[1].ID = e.Options[0].ID }, ErrInvalidPollOptions},
		"max on single":    {func(e *PollEdit) { e.MaxChoices = 2 }, ErrInvalidPollMaxChoices},
		"max above count":  {func(e *PollEdit) { e.MultiSelect, e.MaxChoices = true, 9 }, ErrInvalidPollMaxChoices},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			input := PollEdit{Title: "T", Options: editRows(options)}
			tc.edit(&input)
			if _, err := polls.Edit(context.Background(), 1, poll.Slug, input, poll.Version); !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestEditRemovingVotedOptionNeedsConfirmation(t *testing.T) {
	polls, votes, repo, poll, options := editFixture(t, nil)
	ctx := context.Background()
	for id := int64(2); id <= 4; id++ {
		if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: named(id, "V"), OptionIDs: []int64{options[0].ID}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: named(5, "W"), OptionIDs: []int64{options[1].ID}}); err != nil {
		t.Fatal(err)
	}
	input := PollEdit{Title: "T", Options: editRows(options[1:])}

	_, err := polls.Edit(ctx, 1, poll.Slug, input, poll.Version)
	var confirmation RemovalConfirmationError
	if !errors.As(err, &confirmation) || !errors.Is(err, ErrRemovalNeedsConfirmation) {
		t.Fatalf("error = %v, want a removal confirmation", err)
	}
	if len(confirmation.Removed) != 1 || confirmation.Removed[0].Label != "Pizza" || confirmation.Removed[0].Votes != 3 {
		t.Fatalf("removed = %+v, want Pizza with 3 votes", confirmation.Removed)
	}
	if len(repo.options[poll.ID]) != 3 {
		t.Fatal("an unconfirmed edit changed the options")
	}

	input.ConfirmRemoval = true
	if _, err := polls.Edit(ctx, 1, poll.Slug, input, poll.Version); err != nil {
		t.Fatalf("confirmed Edit() error = %v", err)
	}
	if len(repo.options[poll.ID]) != 2 {
		t.Fatalf("options = %+v, want Pizza removed", repo.options[poll.ID])
	}
	if _, voted, _ := repo.FindVote(ctx, poll.ID, 2); voted {
		t.Fatal("a vote for only the removed option survived")
	}
	if _, voted, _ := repo.FindVote(ctx, poll.ID, 5); !voted {
		t.Fatal("a vote for a kept option was lost")
	}
}

func TestEditRemovingUnvotedOptionNeedsNoConfirmation(t *testing.T) {
	polls, _, repo, poll, options := editFixture(t, nil)
	input := PollEdit{Title: "T", Options: editRows(options)}
	input.Options[2].Label = ""
	if _, err := polls.Edit(context.Background(), 1, poll.Slug, input, poll.Version); err != nil {
		t.Fatalf("Edit() error = %v", err)
	}
	if len(repo.options[poll.ID]) != 2 {
		t.Fatalf("options = %+v, want one removed", repo.options[poll.ID])
	}
}

func TestEditSelectionModeSwitch(t *testing.T) {
	polls, votes, _, poll, options := editFixture(t, func(i *PollInput) { i.MultiSelect = true })
	ctx := context.Background()
	input := PollEdit{Title: "T", MultiSelect: false, Options: editRows(options)}

	// Multiple to single is fine while every vote has one option.
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: named(2, "A"), OptionIDs: []int64{options[0].ID}}); err != nil {
		t.Fatal(err)
	}
	// Single to multiple keeps the votes; with several options on one vote the
	// reverse switch is refused.
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: named(3, "B"), OptionIDs: []int64{options[0].ID, options[1].ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := polls.Edit(ctx, 1, poll.Slug, input, poll.Version); !errors.Is(err, ErrMultiVoteExists) {
		t.Fatalf("error = %v, want ErrMultiVoteExists", err)
	}
	input.MultiSelect, input.MaxChoices = true, 2
	updated, err := polls.Edit(ctx, 1, poll.Slug, input, poll.Version)
	if err != nil || !updated.MultiSelect || updated.MaxChoices != 2 {
		t.Fatalf("Edit() = %+v, %v; want multiple select with maximum 2", updated, err)
	}
}

func TestEditDatePollSlots(t *testing.T) {
	repo := newPollMemory()
	polls, _ := NewPollService(repo)
	ctx := context.Background()
	poll, err := polls.Create(ctx, 1, datePollInput())
	if err != nil {
		t.Fatal(err)
	}
	votes, _ := NewVoteService(repo, &pollUsersStub{})
	options := repo.options[poll.ID]
	answers := map[int64]int{options[0].ID: AnswerYes, options[1].ID: AnswerMaybe, options[2].ID: AnswerNo}
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: named(2, "A"), Answers: answers}); err != nil {
		t.Fatal(err)
	}

	// Moving a slot keeps its answers; a new slot sorts into place.
	rows := editRows(options)
	rows[0].Slot.Date = "2027-03-05"
	rows = append(rows, OptionEdit{Slot: SlotInput{Date: "2027-03-02", Start: "12:00"}})
	updated, err := polls.Edit(ctx, 1, poll.Slug, PollEdit{Title: "Team", Options: rows}, poll.Version)
	if err != nil {
		t.Fatalf("Edit() error = %v", err)
	}
	got := repo.options[poll.ID]
	if len(got) != 4 || got[0].SlotDate != "2027-03-02" || got[3].SlotDate != "2027-03-05" || got[3].ID != options[0].ID {
		t.Fatalf("slots = %+v, want sorted with the moved slot last and its ID kept", got)
	}
	if updated.TimeZone != "Europe/Budapest" {
		t.Fatalf("time zone = %q, want it kept", updated.TimeZone)
	}

	// Removing a slot with answers asks first.
	rows = editRows(got)
	rows[0] = OptionEdit{ID: rows[0].ID}
	_, err = polls.Edit(ctx, 1, poll.Slug, PollEdit{Title: "Team", Options: rows}, updated.Version)
	var confirmation RemovalConfirmationError
	if !errors.As(err, &confirmation) || len(confirmation.Removed) != 1 || confirmation.Removed[0].Votes != 1 {
		t.Fatalf("error = %v, want a confirmation for one answered slot", err)
	}

	// Bad slots and an empty slot list are refused.
	bad := editRows(got)
	bad[0].Slot.Date = "tomorrow"
	if _, err := polls.Edit(ctx, 1, poll.Slug, PollEdit{Title: "Team", Options: bad}, updated.Version); !errors.Is(err, ErrInvalidPollSlots) {
		t.Fatalf("bad slot error = %v", err)
	}
	if _, err := polls.Edit(ctx, 1, poll.Slug, PollEdit{Title: "Team"}, updated.Version); !errors.Is(err, ErrInvalidPollSlots) {
		t.Fatalf("no slots error = %v", err)
	}
}

func TestDeletePoll(t *testing.T) {
	polls, _, repo, poll, _ := editFixture(t, nil)
	ctx := context.Background()
	if err := polls.Delete(ctx, 2, poll.Slug); !errors.Is(err, ErrNotPollCreator) {
		t.Fatalf("other account Delete() = %v, want ErrNotPollCreator", err)
	}
	if err := polls.Delete(ctx, 1, poll.Slug); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, ok := repo.polls[poll.Slug]; ok {
		t.Fatal("poll survived Delete")
	}
	if err := polls.Delete(ctx, 1, poll.Slug); !errors.Is(err, ErrPollNotFound) {
		t.Fatalf("second Delete() = %v, want ErrPollNotFound", err)
	}
}

func TestCreationRateLimit(t *testing.T) {
	repo := newPollMemory()
	polls, _ := NewPollService(repo)
	limiter, err := NewRateLimiter(RateLimitConfig{Limit: 2, Window: time.Hour, MaxKeys: 10})
	if err != nil {
		t.Fatal(err)
	}
	polls.SetCreationLimiter(limiter)
	ctx := context.Background()
	for range 2 {
		if _, err := polls.Create(ctx, 1, validPollInput()); err != nil {
			t.Fatalf("Create() error = %v", err)
		}
	}
	_, err = polls.Create(ctx, 1, validPollInput())
	var limited RateLimitError
	if !errors.Is(err, ErrRateLimited) || !errors.As(err, &limited) || limited.RetryAfter <= 0 {
		t.Fatalf("third Create() error = %v, want a rate limit with retry time", err)
	}
	if _, err := polls.Create(ctx, 2, validPollInput()); err != nil {
		t.Fatalf("another account's Create() error = %v, want its own budget", err)
	}
	if len(repo.polls) != 3 {
		t.Fatalf("%d polls stored, want 3", len(repo.polls))
	}
}
