//go:build integration

package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/tewecske/pollvotr/internal/service"
)

func TestPollRepositoryUpdatePollContent(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, _ := NewPollRepository(harness.DB)
	creator := insertIntegrationUser(t, harness, "creator@example.test")
	ann := insertIntegrationUser(t, harness, "ann@example.test")
	bob := insertIntegrationUser(t, harness, "bob@example.test")
	input := newTestPoll("7XK2M9QRT4VW8B3N", creator)
	input.MultiSelect = true
	poll, options, err := polls.CreatePoll(ctx, input, testOptions("Pizza", "Sushi", "Soup"))
	if err != nil {
		t.Fatal(err)
	}
	pizza, sushi, soup := options[0], options[1], options[2]
	if err := polls.SaveVote(ctx, poll.ID, ann, []int64{pizza.ID}, 150, true); err != nil {
		t.Fatal(err)
	}
	if err := polls.SaveVote(ctx, poll.ID, bob, []int64{pizza.ID, sushi.ID}, 150, true); err != nil {
		t.Fatal(err)
	}

	// Swap positions, rename, add one, and remove Soup in one edit.
	edited := poll
	edited.Title, edited.Description, edited.LastActivityAt, edited.UpdatedAt = "Dinner?", "", 300, 300
	updated, err := polls.UpdatePollContent(ctx, edited, poll.Version, service.OptionChange{
		Remove: []int64{soup.ID},
		Update: []service.PollOption{{ID: sushi.ID, Position: 0, Label: "Sushi"}, {ID: pizza.ID, Position: 1, Label: "Burger"}},
		Add:    []service.PollOption{{Position: 2, Label: "Salad"}},
	})
	if err != nil || updated.Version != poll.Version+1 || updated.Title != "Dinner?" || updated.LastActivityAt != 300 {
		t.Fatalf("UpdatePollContent() = %+v, %v", updated, err)
	}
	_, found, err := polls.FindPollBySlug(ctx, poll.Slug)
	if err != nil || len(found) != 3 || found[0].ID != sushi.ID || found[1].Label != "Burger" || found[1].ID != pizza.ID || found[2].Label != "Salad" {
		t.Fatalf("options after edit = %+v, %v", found, err)
	}
	if ids, voted, _ := polls.FindVote(ctx, poll.ID, ann); !voted || len(ids) != 1 || ids[0] != pizza.ID {
		t.Fatalf("Ann's vote = %v, %v; want it kept on the renamed option", ids, voted)
	}

	// A stale version is a conflict; a vanished poll is not.
	if _, err := polls.UpdatePollContent(ctx, edited, poll.Version, service.OptionChange{}); !service.IsWriteConflict(err) {
		t.Fatalf("stale edit error = %v, want a write conflict", err)
	}
	if _, err := polls.UpdatePollContent(ctx, service.Poll{ID: poll.ID + 99, Title: "x"}, 0, service.OptionChange{}); !errors.Is(err, service.ErrRecordNotFound) {
		t.Fatalf("vanished poll error = %v, want not-found rather than a conflict", err)
	}

	// Removing the only option of a vote drops the vote, so its voter can vote
	// again and the voter count is true.
	_, found, _ = polls.FindPollBySlug(ctx, poll.Slug)
	edited.MultiSelect = true
	again, err := polls.UpdatePollContent(ctx, edited, updated.Version, service.OptionChange{
		Remove: []int64{pizza.ID},
		Update: []service.PollOption{{ID: sushi.ID, Position: 0, Label: "Sushi"}, {ID: found[2].ID, Position: 1, Label: "Salad"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, voted, _ := polls.FindVote(ctx, poll.ID, ann); voted {
		t.Fatal("Ann's vote survived the removal of its only option")
	}
	tally, _ := polls.Tally(ctx, poll.ID, false)
	if tally.Voters != 1 || tally.Options[sushi.ID].Count != 1 {
		t.Fatalf("tally = %+v, want only Bob's vote on Sushi", tally)
	}
	var count int
	if err := harness.DB.QueryRowContext(ctx, "SELECT count(*) FROM votes WHERE poll_id = $1", poll.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("votes = %d, %v; want 1", count, err)
	}

	// Single select is refused while a vote has several options, and nothing
	// of the refused edit stays.
	_ = polls.SaveVote(ctx, poll.ID, bob, []int64{sushi.ID, found[2].ID}, 400, true)
	single := edited
	single.MultiSelect, single.Title = false, "Changed"
	if _, err := polls.UpdatePollContent(ctx, single, again.Version, service.OptionChange{RequireSingle: true}); !errors.Is(err, service.ErrMultiVoteExists) {
		t.Fatalf("single switch error = %v, want ErrMultiVoteExists", err)
	}
	stored, _, _ := polls.FindPollBySlug(ctx, poll.Slug)
	if !stored.MultiSelect || stored.Title != "Dinner?" || stored.Version != again.Version {
		t.Fatalf("poll after a refused edit = %+v, want it unchanged", stored)
	}
}

func TestPollRepositoryUpdatesDateSlots(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, _ := NewPollRepository(harness.DB)
	creator := insertIntegrationUser(t, harness, "creator@example.test")
	voter := insertIntegrationUser(t, harness, "voter@example.test")
	input := newTestPoll("AAAAAAAAAAAAAAAB", creator)
	input.Kind, input.TimeZone = service.PollKindDate, "Europe/Budapest"
	poll, slots, err := polls.CreatePoll(ctx, input, []service.PollOption{
		{Position: 0, SlotDate: "2027-03-01"}, {Position: 1, SlotDate: "2027-03-02", StartsAt: "18:00", EndsAt: "19:00"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := polls.SaveAnswers(ctx, poll.ID, voter, map[int64]int{slots[0].ID: service.AnswerYes, slots[1].ID: service.AnswerMaybe}, 150, true); err != nil {
		t.Fatal(err)
	}
	// Move the first slot after the second and add an earlier one.
	updated, err := polls.UpdatePollContent(ctx, poll, poll.Version, service.OptionChange{
		Update: []service.PollOption{{ID: slots[1].ID, Position: 1, SlotDate: "2027-03-02", StartsAt: "18:00", EndsAt: "19:00"}, {ID: slots[0].ID, Position: 2, SlotDate: "2027-03-09", StartsAt: "09:30"}},
		Add:    []service.PollOption{{Position: 0, SlotDate: "2027-02-27"}},
	})
	if err != nil {
		t.Fatalf("UpdatePollContent() error = %v", err)
	}
	if updated.TimeZone != "Europe/Budapest" {
		t.Fatalf("time zone = %q, want it kept", updated.TimeZone)
	}
	_, found, _ := polls.FindPollBySlug(ctx, poll.Slug)
	if len(found) != 3 || found[0].SlotDate != "2027-02-27" || found[2].ID != slots[0].ID || found[2].StartsAt != "09:30" || found[2].EndsAt != "" {
		t.Fatalf("slots = %+v", found)
	}
	answers, voted, _ := polls.FindAnswers(ctx, poll.ID, voter)
	if !voted || answers[slots[0].ID] != service.AnswerYes || answers[slots[1].ID] != service.AnswerMaybe {
		t.Fatalf("answers = %v, want both kept with the moved slots", answers)
	}
}

func TestPollRepositoryDeleteAndAdminList(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, _ := NewPollRepository(harness.DB)
	creator := insertIntegrationUser(t, harness, "creator@example.test")
	voter := insertIntegrationUser(t, harness, "voter@example.test")
	guest := insertGuest(t, harness.DB, 100)
	first, options, err := polls.CreatePoll(ctx, newTestPoll("AAAAAAAAAAAAAAAC", creator), testOptions("A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	second := newTestPoll("AAAAAAAAAAAAAAAD", guest)
	second.CreatedAt = 200
	if _, _, err := polls.CreatePoll(ctx, second, testOptions("C", "D")); err != nil {
		t.Fatal(err)
	}
	if err := polls.SaveVote(ctx, first.ID, voter, []int64{options[0].ID}, 150, true); err != nil {
		t.Fatal(err)
	}

	rows, total, err := polls.ListAdminPolls(ctx, 1, 0)
	if err != nil || total != 2 || len(rows) != 1 || rows[0].Poll.Slug != "AAAAAAAAAAAAAAAD" || !rows[0].CreatorGuest {
		t.Fatalf("first page = %+v, total %d, %v; want the newest (guest) poll only", rows, total, err)
	}
	rows, _, err = polls.ListAdminPolls(ctx, 1, 1)
	if err != nil || len(rows) != 1 || rows[0].Poll.Slug != first.Slug || rows[0].VoteCount != 1 || rows[0].CreatorEmail != "creator@example.test" {
		t.Fatalf("second page = %+v, %v; want the first poll with its creator and vote", rows, err)
	}
	if count, err := polls.CountVotes(ctx, first.ID); err != nil || count != 1 {
		t.Fatalf("CountVotes() = %d, %v", count, err)
	}

	if err := polls.DeletePoll(ctx, first.ID); err != nil {
		t.Fatalf("DeletePoll() error = %v", err)
	}
	for table, query := range map[string]string{
		"poll_options": "SELECT count(*) FROM poll_options WHERE poll_id = $1",
		"votes":        "SELECT count(*) FROM votes WHERE poll_id = $1",
		"vote_answers": "SELECT count(*) FROM vote_answers WHERE option_id = $1",
	} {
		arg := first.ID
		if table == "vote_answers" {
			arg = options[0].ID
		}
		var count int
		if err := harness.DB.QueryRowContext(ctx, query, arg).Scan(&count); err != nil || count != 0 {
			t.Errorf("%s rows after delete = %d, %v; want none", table, count, err)
		}
	}
	if err := polls.DeletePoll(ctx, first.ID); !errors.Is(err, service.ErrPollNotFound) {
		t.Fatalf("second DeletePoll() error = %v, want ErrPollNotFound", err)
	}
}
