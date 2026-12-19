package service

import (
	"context"
	"errors"
	"testing"
)

func datePollInput() PollInput {
	return PollInput{
		Kind:     PollKindDate,
		Settings: DefaultPollSettings(),
		Title:    "Team meeting",
		TimeZone: "Europe/Budapest",
		Slots: []SlotInput{
			{Date: "2027-03-02", Start: "18:00", End: "19:30"},
			{Date: "2027-03-01"},
			{},
			{Date: "2027-03-02", Start: "09:00"},
		},
	}
}

func TestDatePollCreateSortsSlots(t *testing.T) {
	repo := newPollMemory()
	polls, _ := NewPollService(repo)
	poll, err := polls.Create(context.Background(), 1, datePollInput())
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if poll.Kind != PollKindDate || poll.TimeZone != "Europe/Budapest" || poll.MultiSelect || poll.MaxChoices != 0 {
		t.Fatalf("poll = %+v, want a date poll in Europe/Budapest", poll)
	}
	options := repo.options[poll.ID]
	want := []PollOption{{SlotDate: "2027-03-01"}, {SlotDate: "2027-03-02", StartsAt: "09:00"}, {SlotDate: "2027-03-02", StartsAt: "18:00", EndsAt: "19:30"}}
	if len(options) != len(want) {
		t.Fatalf("options = %+v, want %d slots", options, len(want))
	}
	for i, option := range options {
		if option.Position != i || option.SlotDate != want[i].SlotDate || option.StartsAt != want[i].StartsAt || option.EndsAt != want[i].EndsAt {
			t.Errorf("option %d = %+v, want %+v at position %d", i, option, want[i], i)
		}
	}
}

func TestDatePollCreateValidation(t *testing.T) {
	cases := map[string]struct {
		mutate func(*PollInput)
		want   error
	}{
		"no zone":        {func(in *PollInput) { in.TimeZone = "" }, ErrInvalidPollTimeZone},
		"unknown zone":   {func(in *PollInput) { in.TimeZone = "Mars/Base" }, ErrInvalidPollTimeZone},
		"local zone":     {func(in *PollInput) { in.TimeZone = "Local" }, ErrInvalidPollTimeZone},
		"no slots":       {func(in *PollInput) { in.Slots = []SlotInput{{}} }, ErrInvalidPollSlots},
		"bad date":       {func(in *PollInput) { in.Slots = []SlotInput{{Date: "2027-02-30"}} }, ErrInvalidPollSlots},
		"bad time":       {func(in *PollInput) { in.Slots = []SlotInput{{Date: "2027-03-01", Start: "25:00"}} }, ErrInvalidPollSlots},
		"end only":       {func(in *PollInput) { in.Slots = []SlotInput{{Date: "2027-03-01", End: "10:00"}} }, ErrInvalidPollSlots},
		"end before":     {func(in *PollInput) { in.Slots = []SlotInput{{Date: "2027-03-01", Start: "10:00", End: "09:00"}} }, ErrInvalidPollSlots},
		"time no date":   {func(in *PollInput) { in.Slots = []SlotInput{{Start: "10:00"}} }, ErrInvalidPollSlots},
		"duplicate slot": {func(in *PollInput) { in.Slots = []SlotInput{{Date: "2027-03-01"}, {Date: "2027-03-01"}} }, ErrInvalidPollSlots},
		"too many": {func(in *PollInput) {
			in.Slots = nil
			for i := range MaxPollSlots + 1 {
				in.Slots = append(in.Slots, SlotInput{Date: "2027-03-01", Start: string(rune('0'+i/10)) + string(rune('0'+i%10)) + ":00"})
			}
		}, ErrInvalidPollSlots},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			polls, _ := NewPollService(newPollMemory())
			input := datePollInput()
			tc.mutate(&input)
			if _, err := polls.Create(context.Background(), 1, input); !errors.Is(err, tc.want) {
				t.Errorf("Create() error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDatePollVoteResultsAndBestSlot(t *testing.T) {
	votes, repo, _, poll, options := newVoteFixture(t, func(in *PollInput) { *in = datePollInput() })
	ctx := context.Background()
	repo.names[2], repo.names[3] = "Ann", "Bob"
	ann, bob := named(2, "Ann"), named(3, "Bob")

	// Skipped slots count as no.
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: ann, Answers: map[int64]int{options[0].ID: AnswerYes, options[1].ID: AnswerMaybe}}); err != nil {
		t.Fatalf("Cast(ann) error = %v", err)
	}
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: bob, Answers: map[int64]int{options[1].ID: AnswerYes, options[2].ID: AnswerYes}}); err != nil {
		t.Fatalf("Cast(bob) error = %v", err)
	}
	view, err := votes.View(ctx, poll.Slug, ann)
	if err != nil || !view.ShowResults || view.Voters != 2 || len(view.Slots) != 3 {
		t.Fatalf("view = %+v, %v; want 2 voters and 3 slots", view, err)
	}
	counts := [][3]int{{1, 0, 1}, {1, 1, 0}, {1, 0, 1}}
	for i, slot := range view.Slots {
		if [3]int{slot.Yes, slot.Maybe, slot.No} != counts[i] {
			t.Errorf("slot %d counts = %d/%d/%d, want %v", i, slot.Yes, slot.Maybe, slot.No, counts[i])
		}
		// Slots 0 and 1 tie on yes; slot 1 has the maybe.
		if slot.Best != (i == 1) {
			t.Errorf("slot %d best = %t", i, slot.Best)
		}
	}
	if view.Slots[0].Mine != AnswerYes || view.Slots[2].Mine != AnswerNo {
		t.Errorf("viewer answers = %+v, want yes then no", view.Slots)
	}
	if len(view.Ballots) != 2 || view.Ballots[0].Name != "Ann" || view.Ballots[0].Answers[0] != AnswerYes || view.Ballots[1].Answers[2] != AnswerYes {
		t.Errorf("ballots = %+v, want Ann then Bob in slot order", view.Ballots)
	}
}

func TestDatePollBestSlotTieAndEmpty(t *testing.T) {
	options := []PollOption{{ID: 1}, {ID: 2}, {ID: 3}}
	if got := bestSlot(options, nil); got != -1 {
		t.Errorf("empty best = %d, want -1", got)
	}
	tally := map[int64]SlotTally{1: {Yes: 2}, 2: {Yes: 2}, 3: {Yes: 1, Maybe: 5}}
	if got := bestSlot(options, tally); got != 0 {
		t.Errorf("tie best = %d, want the earliest slot 0", got)
	}
}

func TestDatePollAnonymousHidesNamesAndInvalidBallot(t *testing.T) {
	votes, repo, _, poll, options := newVoteFixture(t, func(in *PollInput) { *in = datePollInput() })
	ctx := context.Background()
	repo.names[2] = "Ann"
	ann := named(2, "Ann")

	for name, answers := range map[string]map[int64]int{
		"unknown slot": {9999: AnswerYes},
		"bad answer":   {options[0].ID: 3},
		"negative":     {options[0].ID: -1},
	} {
		if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: ann, Answers: answers}); !errors.Is(err, ErrInvalidBallot) {
			t.Errorf("%s: Cast() error = %v, want ErrInvalidBallot", name, err)
		}
	}
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: User{ID: 4}, Answers: map[int64]int{options[0].ID: AnswerYes}}); !errors.Is(err, ErrDisplayNameRequired) {
		t.Errorf("nameless Cast() error = %v, want ErrDisplayNameRequired", err)
	}
	// A vote of all no is a vote.
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: ann}); err != nil {
		t.Fatalf("all no Cast() error = %v", err)
	}
	view, _ := votes.View(ctx, poll.Slug, ann)
	if !view.HasVoted || view.Voters != 1 || view.Slots[0].No != 1 || view.Slots[0].Best {
		t.Errorf("view after all no = %+v", view)
	}
}
