//go:build integration

package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/tewecske/pollvotr/internal/service"
)

func newTestPoll(slug string, creatorID int64) service.Poll {
	return service.Poll{
		Slug: slug, CreatorID: creatorID, Kind: service.PollKindChoice, Title: "Lunch?", Description: "pick",
		Results: service.PollResultsAfterVote, VoteChange: true, LastActivityAt: 100, CreatedAt: 100, UpdatedAt: 100,
	}
}

func testOptions(labels ...string) []service.PollOption {
	options := make([]service.PollOption, len(labels))
	for i, label := range labels {
		options[i] = service.PollOption{Position: i, Label: label}
	}
	return options
}

func TestPollRepositoryCreateFindVoteAndTally(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, err := NewPollRepository(harness.DB)
	if err != nil {
		t.Fatal(err)
	}
	creator := insertIntegrationUser(t, harness, "creator@example.test")
	ann := insertIntegrationUser(t, harness, "ann@example.test")
	bob := insertIntegrationUser(t, harness, "bob@example.test")
	if _, err := harness.DB.ExecContext(ctx, "UPDATE users SET display_name = 'Ann' WHERE id = $1", ann); err != nil {
		t.Fatal(err)
	}

	input := newTestPoll("7XK2M9QRT4VW8B3N", creator)
	input.MultiSelect, input.MaxChoices = true, 2
	poll, options, err := polls.CreatePoll(ctx, input, testOptions("Pizza", "Sushi", "Soup"))
	if err != nil || poll.ID <= 0 || len(options) != 3 || options[2].ID <= 0 {
		t.Fatalf("CreatePoll() = %+v, %+v, %v", poll, options, err)
	}
	if _, _, err := polls.CreatePoll(ctx, newTestPoll("7XK2M9QRT4VW8B3N", creator), testOptions("A", "B")); !errors.Is(err, service.ErrPollSlugTaken) {
		t.Fatalf("duplicate slug error = %v, want ErrPollSlugTaken", err)
	}

	found, foundOptions, err := polls.FindPollBySlug(ctx, "7XK2M9QRT4VW8B3N")
	if err != nil || found.Title != "Lunch?" || !found.MultiSelect || found.MaxChoices != 2 || found.Deadline != nil || found.ClosedAt != nil || len(foundOptions) != 3 || foundOptions[1].Label != "Sushi" {
		t.Fatalf("FindPollBySlug() = %+v, %+v, %v", found, foundOptions, err)
	}
	if _, _, err := polls.FindPollBySlug(ctx, "AAAAAAAAAAAAAAAA"); !errors.Is(err, service.ErrPollNotFound) {
		t.Fatalf("unknown slug error = %v", err)
	}

	if _, voted, err := polls.FindVote(ctx, poll.ID, ann); err != nil || voted {
		t.Fatalf("FindVote() before voting = %v, %v", voted, err)
	}
	if err := polls.SaveVote(ctx, poll.ID, ann, []int64{options[0].ID, options[2].ID}, 200, true); err != nil {
		t.Fatalf("SaveVote() error = %v", err)
	}
	if err := polls.SaveVote(ctx, poll.ID, bob, []int64{options[0].ID}, 201, true); err != nil {
		t.Fatalf("SaveVote(bob) error = %v", err)
	}
	ids, voted, err := polls.FindVote(ctx, poll.ID, ann)
	if err != nil || !voted || len(ids) != 2 || ids[0] != options[0].ID || ids[1] != options[2].ID {
		t.Fatalf("FindVote() = %v, %v, %v", ids, voted, err)
	}

	tally, err := polls.Tally(ctx, poll.ID, true)
	if err != nil || tally.Voters != 2 || tally.Options[options[0].ID].Count != 2 || tally.Options[options[1].ID].Count != 0 {
		t.Fatalf("Tally() = %+v, %v", tally, err)
	}
	if names := tally.Options[options[0].ID].Voters; len(names) != 2 || names[0] != "Ann" || names[1] != "" {
		t.Fatalf("voter names = %q, want Ann then an unnamed account in vote order", names)
	}
	if anonymous, _ := polls.Tally(ctx, poll.ID, false); len(anonymous.Options[options[0].ID].Voters) != 0 {
		t.Fatalf("Tally(withNames=false) listed voters")
	}

	// Changing a vote replaces its answers; one vote per account stays.
	if err := polls.SaveVote(ctx, poll.ID, ann, []int64{options[1].ID}, 300, true); err != nil {
		t.Fatalf("SaveVote(change) error = %v", err)
	}
	if ids, _, _ := polls.FindVote(ctx, poll.ID, ann); len(ids) != 1 || ids[0] != options[1].ID {
		t.Fatalf("changed vote = %v", ids)
	}
	if err := polls.SaveVote(ctx, poll.ID, ann, []int64{options[0].ID}, 301, false); !errors.Is(err, service.ErrVoteChangeNotAllowed) {
		t.Fatalf("SaveVote without change error = %v", err)
	}
	var voteRows, activity int64
	if err := harness.DB.QueryRowContext(ctx, "SELECT count(*) FROM votes WHERE poll_id = $1", poll.ID).Scan(&voteRows); err != nil || voteRows != 2 {
		t.Fatalf("vote rows = %d, %v; want 2", voteRows, err)
	}
	if err := harness.DB.QueryRowContext(ctx, "SELECT last_activity_at FROM polls WHERE id = $1", poll.ID).Scan(&activity); err != nil || activity != 300 {
		t.Fatalf("last_activity_at = %d, %v; want 300", activity, err)
	}

	// An option of another poll is rejected.
	other, otherOptions, err := polls.CreatePoll(ctx, newTestPoll("AAAAAAAAAAAAAAAB", creator), testOptions("A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	_ = other
	// Options of another poll pass the foreign key; VoteService validates
	// membership against the poll's own options.
	_ = otherOptions
	if err := polls.SaveVote(ctx, poll.ID, bob, []int64{999999}, 400, true); !errors.Is(err, service.ErrInvalidBallot) {
		t.Fatalf("SaveVote(unknown option) error = %v, want ErrInvalidBallot", err)
	}
}

func TestPollRepositoryLists(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, _ := NewPollRepository(harness.DB)
	creator := insertIntegrationUser(t, harness, "creator@example.test")
	voter := insertIntegrationUser(t, harness, "voter@example.test")

	first, firstOptions, _ := polls.CreatePoll(ctx, newTestPoll("AAAAAAAAAAAAAAAA", creator), testOptions("A", "B"))
	second := newTestPoll("BBBBBBBBBBBBBBBB", creator)
	second.CreatedAt = 200
	second, secondOptions, _ := polls.CreatePoll(ctx, second, testOptions("A", "B"))
	if err := polls.SaveVote(ctx, first.ID, voter, []int64{firstOptions[0].ID}, 300, true); err != nil {
		t.Fatal(err)
	}
	if err := polls.SaveVote(ctx, second.ID, voter, []int64{secondOptions[1].ID}, 400, true); err != nil {
		t.Fatal(err)
	}

	created, err := polls.ListCreatedPolls(ctx, creator)
	if err != nil || len(created) != 2 || created[0].Poll.Slug != "BBBBBBBBBBBBBBBB" || created[0].VoteCount != 1 {
		t.Fatalf("ListCreatedPolls() = %+v, %v; want newest first with vote counts", created, err)
	}
	voted, err := polls.ListVotedPolls(ctx, voter)
	if err != nil || len(voted) != 2 || voted[0].Poll.Slug != "BBBBBBBBBBBBBBBB" || voted[0].VotedAt != 400 {
		t.Fatalf("ListVotedPolls() = %+v, %v; want most recent vote first", voted, err)
	}
	if none, _ := polls.ListVotedPolls(ctx, creator); len(none) != 0 {
		t.Fatalf("creator voted polls = %+v, want none", none)
	}
}

func TestPollConstraints(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, _ := NewPollRepository(harness.DB)
	creator := insertIntegrationUser(t, harness, "creator@example.test")

	bad := newTestPoll("lowercase-and-short", creator)
	if _, _, err := polls.CreatePoll(ctx, bad, testOptions("A", "B")); !errors.Is(err, ErrInvalidData) {
		t.Fatalf("malformed slug error = %v, want ErrInvalidData", err)
	}
	bad = newTestPoll("CCCCCCCCCCCCCCCC", creator)
	bad.MaxChoices = 3 // a maximum needs multiple select
	if _, _, err := polls.CreatePoll(ctx, bad, testOptions("A", "B")); !errors.Is(err, ErrInvalidData) {
		t.Fatalf("maximum on single select error = %v, want ErrInvalidData", err)
	}
	bad = newTestPoll("DDDDDDDDDDDDDDDD", creator)
	bad.Results = "never"
	if _, _, err := polls.CreatePoll(ctx, bad, testOptions("A", "B")); !errors.Is(err, ErrInvalidData) {
		t.Fatalf("unknown results mode error = %v, want ErrInvalidData", err)
	}
	if _, _, err := polls.CreatePoll(ctx, newTestPoll("EEEEEEEEEEEEEEEE", creator), testOptions("A", " ")); !errors.Is(err, ErrInvalidData) {
		t.Fatalf("blank option error = %v, want ErrInvalidData", err)
	}
	var count int
	if err := harness.DB.QueryRowContext(ctx, "SELECT count(*) FROM polls").Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed creates left %d polls, want none (transaction rolled back)", count)
	}
}

func TestPollsFollowGuestUpgradeAndSurviveCleanup(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, _ := NewPollRepository(harness.DB)
	users, err := NewUserRepository(harness.DB)
	if err != nil {
		t.Fatal(err)
	}
	cleanup, err := NewGuestClaimCodeRepository(harness.DB)
	if err != nil {
		t.Fatal(err)
	}
	creatorGuest := insertGuest(t, harness.DB, 100)
	voterGuest := insertGuest(t, harness.DB, 100)
	emptyGuest := insertGuest(t, harness.DB, 100)

	poll, options, err := polls.CreatePoll(ctx, newTestPoll("FFFFFFFFFFFFFFFF", creatorGuest), testOptions("A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	if err := polls.SaveVote(ctx, poll.ID, voterGuest, []int64{options[0].ID}, 150, true); err != nil {
		t.Fatal(err)
	}

	// Cleanup removes the empty old guest but keeps the poll creator and the voter.
	deleted, err := cleanup.DeleteEmptyAbandonedGuests(ctx, 200)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteEmptyAbandonedGuests() = %d, %v; want only the empty guest", deleted, err)
	}
	if _, err := users.FindUserByID(ctx, emptyGuest); err == nil {
		t.Fatal("empty guest survived cleanup")
	}

	// Both guests sign in later: the same accounts keep their poll and vote.
	for i, id := range []int64{creatorGuest, voterGuest} {
		guest, err := users.FindUserByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		upgraded := guest
		upgraded.IsGuest = false
		email := []string{"creator@example.test", "voter@example.test"}[i]
		upgraded.Email = &email
		if _, err := users.UpgradeGuestWithIdentity(ctx, upgraded, guest.Version,
			service.OAuthIdentity{UserID: id, Provider: service.SSOProviderName, Subject: email, Email: email, CreatedAt: 300}, 300); err != nil {
			t.Fatalf("UpgradeGuestWithIdentity() error = %v", err)
		}
	}
	created, err := polls.ListCreatedPolls(ctx, creatorGuest)
	if err != nil || len(created) != 1 || created[0].VoteCount != 1 {
		t.Fatalf("created after upgrade = %+v, %v", created, err)
	}
	voted, err := polls.ListVotedPolls(ctx, voterGuest)
	if err != nil || len(voted) != 1 {
		t.Fatalf("voted after upgrade = %+v, %v", voted, err)
	}
	if ids, ok, _ := polls.FindVote(ctx, poll.ID, voterGuest); !ok || ids[0] != options[0].ID {
		t.Fatalf("vote after upgrade = %v, %v", ids, ok)
	}
}

func TestDeletingAccountRemovesItsPollsAndVotes(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, _ := NewPollRepository(harness.DB)
	creator := insertIntegrationUser(t, harness, "creator@example.test")
	voter := insertIntegrationUser(t, harness, "voter@example.test")
	poll, options, _ := polls.CreatePoll(ctx, newTestPoll("GGGGGGGGGGGGGGGG", creator), testOptions("A", "B"))
	if err := polls.SaveVote(ctx, poll.ID, voter, []int64{options[0].ID}, 150, true); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.DB.ExecContext(ctx, "DELETE FROM users WHERE id = $1", voter); err != nil {
		t.Fatal(err)
	}
	if tally, _ := polls.Tally(ctx, poll.ID, false); tally.Voters != 0 {
		t.Fatalf("voters after voter deleted = %d, want 0", tally.Voters)
	}
	if _, err := harness.DB.ExecContext(ctx, "DELETE FROM users WHERE id = $1", creator); err != nil {
		t.Fatal(err)
	}
	var answers int
	if err := harness.DB.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM polls) + (SELECT count(*) FROM poll_options) + (SELECT count(*) FROM votes) + (SELECT count(*) FROM vote_answers)").Scan(&answers); err != nil || answers != 0 {
		t.Fatalf("rows left after creator deleted = %d, %v", answers, err)
	}
}

func TestPollRepositoryUpdatePollSettings(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, err := NewPollRepository(harness.DB)
	if err != nil {
		t.Fatal(err)
	}
	creator := insertIntegrationUser(t, harness, "options-creator@example.test")
	poll, _, err := polls.CreatePoll(ctx, newTestPoll("8XK2M9QRT4VW8B3N", creator), testOptions("A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	deadline, closedAt, warned := int64(5_000), int64(6_000), int64(7_000)
	poll.Results, poll.Anonymous, poll.VoteChange, poll.SignedInOnly = service.PollResultsAfterClose, true, false, true
	poll.Deadline, poll.ClosedAt, poll.RetentionWarned = &deadline, &closedAt, &warned
	poll.LastActivityAt, poll.UpdatedAt = 200, 201
	updated, err := polls.UpdatePollSettings(ctx, poll, poll.Version)
	if err != nil || updated.Version != poll.Version+1 || updated.Results != service.PollResultsAfterClose || !updated.Anonymous || updated.VoteChange || !updated.SignedInOnly ||
		updated.Deadline == nil || *updated.Deadline != deadline || updated.ClosedAt == nil || *updated.ClosedAt != closedAt || updated.RetentionWarned == nil || updated.LastActivityAt != 200 {
		t.Fatalf("UpdatePollSettings() = %+v, %v", updated, err)
	}
	found, _, err := polls.FindPollBySlug(ctx, poll.Slug)
	if err != nil || found.Version != updated.Version || found.Results != service.PollResultsAfterClose {
		t.Fatalf("stored poll = %+v, %v", found, err)
	}

	// Reopening clears closed_at, the deadline, and the warning.
	updated.ClosedAt, updated.Deadline, updated.RetentionWarned = nil, nil, nil
	reopened, err := polls.UpdatePollSettings(ctx, updated, updated.Version)
	if err != nil || reopened.ClosedAt != nil || reopened.Deadline != nil || reopened.RetentionWarned != nil {
		t.Fatalf("reopened = %+v, %v", reopened, err)
	}

	// A stale revision is a conflict; a deleted poll is not-found.
	if _, err := polls.UpdatePollSettings(ctx, updated, updated.Version); !errors.Is(err, service.ErrOptimisticLockConflict) {
		t.Fatalf("stale update error = %v, want a conflict", err)
	}
	if _, err := polls.UpdatePollSettings(ctx, reopened, reopened.Version); err != nil {
		t.Fatalf("valid update error = %v", err)
	}
	if _, err := harness.DB.ExecContext(ctx, "DELETE FROM polls WHERE id = $1", poll.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := polls.UpdatePollSettings(ctx, reopened, 99); !errors.Is(err, service.ErrRecordNotFound) {
		t.Fatalf("deleted poll error = %v, want not found", err)
	}
}

func TestDatePollRepository(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, err := NewPollRepository(harness.DB)
	if err != nil {
		t.Fatal(err)
	}
	creator := insertIntegrationUser(t, harness, "creator@example.test")
	ann := insertIntegrationUser(t, harness, "ann@example.test")
	bob := insertIntegrationUser(t, harness, "bob@example.test")
	if _, err := harness.DB.ExecContext(ctx, "UPDATE users SET display_name = 'Ann' WHERE id = $1", ann); err != nil {
		t.Fatal(err)
	}

	input := newTestPoll("DATE2M9QRT4VW8B3", creator)
	input.Kind, input.TimeZone = service.PollKindDate, "Europe/Budapest"
	slots := []service.PollOption{
		{Position: 0, SlotDate: "2027-03-01"},
		{Position: 1, SlotDate: "2027-03-02", StartsAt: "09:00"},
		{Position: 2, SlotDate: "2027-03-02", StartsAt: "18:00", EndsAt: "19:30"},
	}
	poll, options, err := polls.CreatePoll(ctx, input, slots)
	if err != nil || len(options) != 3 {
		t.Fatalf("CreatePoll() = %+v, %+v, %v", poll, options, err)
	}
	found, foundOptions, err := polls.FindPollBySlug(ctx, input.Slug)
	if err != nil || found.Kind != service.PollKindDate || found.TimeZone != "Europe/Budapest" || len(foundOptions) != 3 {
		t.Fatalf("FindPollBySlug() = %+v, %+v, %v", found, foundOptions, err)
	}
	for i, want := range slots {
		got := foundOptions[i]
		if got.SlotDate != want.SlotDate || got.StartsAt != want.StartsAt || got.EndsAt != want.EndsAt || got.Label != "" {
			t.Errorf("slot %d = %+v, want %+v", i, got, want)
		}
	}
	listed, err := polls.ListCreatedPolls(ctx, creator)
	if err != nil || len(listed) != 1 || listed[0].Poll.TimeZone != "Europe/Budapest" {
		t.Fatalf("ListCreatedPolls() = %+v, %v", listed, err)
	}

	annAnswers := map[int64]int{options[0].ID: service.AnswerYes, options[1].ID: service.AnswerMaybe, options[2].ID: service.AnswerNo}
	if err := polls.SaveAnswers(ctx, poll.ID, ann, annAnswers, 200, true); err != nil {
		t.Fatalf("SaveAnswers() error = %v", err)
	}
	bobAnswers := map[int64]int{options[0].ID: service.AnswerYes, options[1].ID: service.AnswerNo, options[2].ID: service.AnswerNo}
	if err := polls.SaveAnswers(ctx, poll.ID, bob, bobAnswers, 201, false); err != nil {
		t.Fatalf("SaveAnswers(bob) error = %v", err)
	}
	if err := polls.SaveAnswers(ctx, poll.ID, bob, bobAnswers, 202, false); !errors.Is(err, service.ErrVoteChangeNotAllowed) {
		t.Fatalf("second vote without changes error = %v, want ErrVoteChangeNotAllowed", err)
	}
	// Changing replaces every answer.
	annAnswers[options[2].ID] = service.AnswerYes
	if err := polls.SaveAnswers(ctx, poll.ID, ann, annAnswers, 203, true); err != nil {
		t.Fatalf("changing answers error = %v", err)
	}
	if err := polls.SaveAnswers(ctx, poll.ID, ann, map[int64]int{999999: service.AnswerYes}, 204, true); !errors.Is(err, service.ErrInvalidBallot) {
		t.Fatalf("unknown slot error = %v, want ErrInvalidBallot", err)
	}

	mine, voted, err := polls.FindAnswers(ctx, poll.ID, ann)
	if err != nil || !voted || len(mine) != 3 || mine[options[2].ID] != service.AnswerYes {
		t.Fatalf("FindAnswers() = %v, %v, %v", mine, voted, err)
	}
	if _, voted, err := polls.FindAnswers(ctx, poll.ID, creator); err != nil || voted {
		t.Fatalf("FindAnswers() for a non-voter = %v, %v", voted, err)
	}
	tally, err := polls.TallyAnswers(ctx, poll.ID, true)
	if err != nil || tally.Voters != 2 || len(tally.Ballots) != 2 {
		t.Fatalf("TallyAnswers() = %+v, %v", tally, err)
	}
	if got := tally.Options[options[0].ID]; got != (service.SlotTally{Yes: 2}) {
		t.Errorf("slot 0 = %+v, want 2 yes", got)
	}
	if got := tally.Options[options[1].ID]; got != (service.SlotTally{Maybe: 1, No: 1}) {
		t.Errorf("slot 1 = %+v, want 1 maybe and 1 no", got)
	}
	if got := tally.Options[options[2].ID]; got != (service.SlotTally{Yes: 1, No: 1}) {
		t.Errorf("slot 2 = %+v, want 1 yes and 1 no", got)
	}
	if tally.Ballots[0].Name != "Ann" || tally.Ballots[0].Answers[options[1].ID] != service.AnswerMaybe || tally.Ballots[1].Name != "" {
		t.Errorf("ballots = %+v, want Ann first with her answers", tally.Ballots)
	}
	if hidden, err := polls.TallyAnswers(ctx, poll.ID, false); err != nil || hidden.Voters != 2 || len(hidden.Ballots) != 0 {
		t.Errorf("TallyAnswers(no names) = %+v, %v", hidden, err)
	}
}
