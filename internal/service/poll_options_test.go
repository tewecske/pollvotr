package service

import (
	"context"
	"errors"
	"testing"
	"time"
)

func (m *pollMemory) UpdatePollSettings(_ context.Context, poll Poll, expectedVersion int64) (Poll, error) {
	for slug, stored := range m.polls {
		if stored.ID != poll.ID {
			continue
		}
		if stored.Version != expectedVersion {
			return Poll{}, ClassifyStaleWrite(false)
		}
		poll.Version = stored.Version + 1
		m.polls[slug] = poll
		return poll, nil
	}
	return Poll{}, ClassifyStaleWrite(true)
}

func optionsFixture(t *testing.T, mutate func(*PollInput)) (*PollService, *VoteService, *pollMemory, Poll, []PollOption) {
	t.Helper()
	votes, repo, _, poll, options := newVoteFixture(t, mutate)
	polls, _ := NewPollService(repo)
	return polls, votes, repo, poll, options
}

func TestCreateStoresSettings(t *testing.T) {
	deadline := time.Now().Add(time.Hour).Unix()
	_, _, _, poll, _ := optionsFixture(t, func(i *PollInput) {
		i.Settings = PollSettings{Results: PollResultsAlways, Anonymous: true, VoteChange: false, SignedInOnly: true, Deadline: &deadline}
	})
	if poll.Results != PollResultsAlways || !poll.Anonymous || poll.VoteChange || !poll.SignedInOnly || poll.Deadline == nil || *poll.Deadline != deadline {
		t.Fatalf("poll = %+v, want the given settings", poll)
	}
}

func TestCreateRejectsBadSettings(t *testing.T) {
	past := time.Now().Add(-time.Minute).Unix()
	tests := []struct {
		name     string
		settings PollSettings
		want     error
	}{
		{"unknown results", PollSettings{Results: "never"}, ErrInvalidPollSettings},
		{"empty results", PollSettings{}, ErrInvalidPollSettings},
		{"past deadline", PollSettings{Results: PollResultsAlways, Deadline: &past}, ErrInvalidPollDeadline},
	}
	for _, test := range tests {
		polls, _ := NewPollService(newPollMemory())
		input := validPollInput()
		input.Settings = test.settings
		if _, err := polls.Create(context.Background(), 1, input); !errors.Is(err, test.want) {
			t.Errorf("%s: Create() error = %v, want %v", test.name, err, test.want)
		}
	}
}

func TestSignedInOnlyBlocksGuestsAndVisitors(t *testing.T) {
	ctx := context.Background()
	_, votes, repo, poll, options := optionsFixture(t, func(i *PollInput) { i.Settings.SignedInOnly = true })
	for name, user := range map[string]User{"visitor": {}, "guest": {ID: 5, IsGuest: true}} {
		input := VoteInput{Slug: poll.Slug, User: user, OptionIDs: []int64{options[0].ID}, DisplayName: "Zoe"}
		if err := votes.Check(ctx, input); !errors.Is(err, ErrSignInRequired) {
			t.Errorf("%s Check() error = %v, want ErrSignInRequired", name, err)
		}
		if err := votes.Cast(ctx, input); !errors.Is(err, ErrSignInRequired) {
			t.Errorf("%s Cast() error = %v, want ErrSignInRequired", name, err)
		}
		if view, _ := votes.View(ctx, poll.Slug, user); !view.NeedsSignIn || view.CanVote {
			t.Errorf("%s view = %+v, want sign in and no vote form", name, view)
		}
	}
	if len(repo.votes) != 0 {
		t.Fatalf("votes = %v, want none stored", repo.votes)
	}
	member := named(7, "Ann")
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: member, OptionIDs: []int64{options[0].ID}}); err != nil {
		t.Fatalf("signed-in Cast() error = %v", err)
	}
	if view, _ := votes.View(ctx, poll.Slug, member); view.NeedsSignIn || !view.CanVote {
		t.Fatalf("signed-in view = %+v", view)
	}
}

func TestAnonymousHidesNamesFromEveryone(t *testing.T) {
	ctx := context.Background()
	_, votes, repo, poll, options := optionsFixture(t, func(i *PollInput) { i.Settings.Anonymous = true; i.Settings.Results = PollResultsAlways })
	repo.names[2] = "Ann"
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: named(2, "Ann"), OptionIDs: []int64{options[0].ID}}); err != nil {
		t.Fatal(err)
	}
	for name, viewer := range map[string]User{"creator": {ID: 1}, "voter": named(2, "Ann"), "visitor": {}} {
		view, err := votes.View(ctx, poll.Slug, viewer)
		if err != nil || view.ShowNames || view.NeedsName || !view.ShowResults {
			t.Fatalf("%s view = %+v, %v", name, view, err)
		}
		if view.Results[0].Count != 1 || len(view.Results[0].Voters) != 0 {
			t.Errorf("%s result = %+v, want a count and no names", name, view.Results[0])
		}
	}
}

func TestDeadlineClosesPoll(t *testing.T) {
	ctx := context.Background()
	_, votes, repo, poll, options := optionsFixture(t, nil)
	soon := time.Now().Add(time.Hour).Unix()
	stored := repo.polls[poll.Slug]
	stored.Deadline = &soon
	repo.polls[poll.Slug] = stored
	voter := named(2, "Ann")
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: voter, OptionIDs: []int64{options[0].ID}}); err != nil {
		t.Fatalf("before the deadline: %v", err)
	}
	past := time.Now().Add(-time.Second).Unix()
	stored.Deadline = &past
	repo.polls[poll.Slug] = stored
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: voter, OptionIDs: []int64{options[1].ID}}); !errors.Is(err, ErrPollClosed) {
		t.Fatalf("after the deadline error = %v, want ErrPollClosed", err)
	}
	if view, _ := votes.View(ctx, poll.Slug, voter); !view.Closed || view.CanVote {
		t.Fatalf("view = %+v, want closed", view)
	}
}

func TestUpdateSettings(t *testing.T) {
	ctx := context.Background()
	polls, _, repo, poll, _ := optionsFixture(t, nil)
	soon := time.Now().Add(time.Hour).Unix()
	next := PollSettings{Results: PollResultsAfterClose, Anonymous: true, VoteChange: false, SignedInOnly: true, Deadline: &soon}

	if _, err := polls.UpdateSettings(ctx, 2, poll.Slug, next, 0); !errors.Is(err, ErrNotPollCreator) {
		t.Fatalf("other account error = %v, want ErrNotPollCreator", err)
	}
	if _, err := polls.UpdateSettings(ctx, 1, "SHORT", next, 0); !errors.Is(err, ErrPollNotFound) {
		t.Fatalf("bad slug error = %v", err)
	}
	bad := next
	bad.Results = "x"
	if _, err := polls.UpdateSettings(ctx, 1, poll.Slug, bad, 0); !errors.Is(err, ErrInvalidPollSettings) {
		t.Fatalf("bad results error = %v", err)
	}
	past := time.Now().Add(-time.Hour).Unix()
	bad = next
	bad.Deadline = &past
	if _, err := polls.UpdateSettings(ctx, 1, poll.Slug, bad, 0); !errors.Is(err, ErrInvalidPollDeadline) {
		t.Fatalf("past deadline error = %v", err)
	}
	if _, err := polls.UpdateSettings(ctx, 1, poll.Slug, next, 5); !IsWriteConflict(err) || errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("stale version error = %v, want a conflict", err)
	}
	updated, err := polls.UpdateSettings(ctx, 1, poll.Slug, next, 0)
	if err != nil || updated.Results != PollResultsAfterClose || !updated.Anonymous || updated.VoteChange || !updated.SignedInOnly || updated.Version != 1 {
		t.Fatalf("UpdateSettings() = %+v, %v", updated, err)
	}
	// An unchanged deadline that has passed is kept; a different past one is refused.
	stored := repo.polls[poll.Slug]
	stored.Deadline = &past
	repo.polls[poll.Slug] = stored
	keep := next
	keep.Deadline = &past
	if _, err := polls.UpdateSettings(ctx, 1, poll.Slug, keep, stored.Version); err != nil {
		t.Fatalf("keeping a passed deadline error = %v", err)
	}
}

func TestCloseAndReopen(t *testing.T) {
	ctx := context.Background()
	polls, votes, repo, poll, options := optionsFixture(t, nil)
	voter := named(2, "Ann")

	if err := polls.Close(ctx, 2, poll.Slug); !errors.Is(err, ErrNotPollCreator) {
		t.Fatalf("Close by another account error = %v", err)
	}
	if err := polls.Reopen(ctx, 1, poll.Slug, ReopenInput{}); !errors.Is(err, ErrPollNotClosed) {
		t.Fatalf("Reopen of an open poll error = %v", err)
	}
	if err := polls.Close(ctx, 1, poll.Slug); err != nil {
		t.Fatal(err)
	}
	if err := polls.Close(ctx, 1, poll.Slug); err != nil {
		t.Fatalf("second Close() error = %v, want a no-op", err)
	}
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: voter, OptionIDs: []int64{options[0].ID}}); !errors.Is(err, ErrPollClosed) {
		t.Fatalf("vote on closed poll error = %v", err)
	}
	if err := polls.Reopen(ctx, 2, poll.Slug, ReopenInput{}); !errors.Is(err, ErrNotPollCreator) {
		t.Fatalf("Reopen by another account error = %v", err)
	}
	warned := int64(5)
	stored := repo.polls[poll.Slug]
	stored.RetentionWarned = &warned
	repo.polls[poll.Slug] = stored
	if err := polls.Reopen(ctx, 1, poll.Slug, ReopenInput{}); err != nil {
		t.Fatalf("Reopen() error = %v", err)
	}
	if got := repo.polls[poll.Slug]; got.ClosedAt != nil || got.RetentionWarned != nil {
		t.Fatalf("reopened poll = %+v, want open and warning reset", got)
	}
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: voter, OptionIDs: []int64{options[0].ID}}); err != nil {
		t.Fatalf("vote after reopening error = %v", err)
	}
}

func TestReopenAfterDeadline(t *testing.T) {
	ctx := context.Background()
	polls, _, repo, poll, _ := optionsFixture(t, nil)
	past := time.Now().Add(-time.Hour).Unix()
	stored := repo.polls[poll.Slug]
	stored.Deadline = &past
	repo.polls[poll.Slug] = stored

	if err := polls.Reopen(ctx, 1, poll.Slug, ReopenInput{}); !errors.Is(err, ErrReopenNeedsDeadline) {
		t.Fatalf("Reopen() without a new deadline error = %v", err)
	}
	if err := polls.Reopen(ctx, 1, poll.Slug, ReopenInput{ReplaceDeadline: true, Deadline: &past}); !errors.Is(err, ErrInvalidPollDeadline) {
		t.Fatalf("Reopen() with a past deadline error = %v", err)
	}
	soon := time.Now().Add(time.Hour).Unix()
	if err := polls.Reopen(ctx, 1, poll.Slug, ReopenInput{ReplaceDeadline: true, Deadline: &soon}); err != nil {
		t.Fatalf("Reopen() with a new deadline error = %v", err)
	}
	if got := repo.polls[poll.Slug]; got.Deadline == nil || *got.Deadline != soon || got.Closed(time.Now()) {
		t.Fatalf("poll = %+v, want open with the new deadline", got)
	}

	stored = repo.polls[poll.Slug]
	stored.Deadline = &past
	repo.polls[poll.Slug] = stored
	if err := polls.Reopen(ctx, 1, poll.Slug, ReopenInput{ReplaceDeadline: true}); err != nil {
		t.Fatalf("Reopen() with no deadline error = %v", err)
	}
	if got := repo.polls[poll.Slug]; got.Deadline != nil {
		t.Fatalf("deadline = %v, want none", *got.Deadline)
	}
}
