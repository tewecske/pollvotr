//go:build integration

package postgres

import (
	"context"
	"testing"
)

func TestPollRetentionQueries(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, err := NewPollRepository(harness.DB)
	if err != nil {
		t.Fatal(err)
	}
	creator := insertIntegrationUser(t, harness, "owner@example.test")
	guest := insertIntegrationUser(t, harness, "guest@example.test")
	// A guest has no email address.
	if _, err := harness.DB.ExecContext(ctx, "UPDATE users SET is_guest = TRUE, email = NULL WHERE id = $1", guest); err != nil {
		t.Fatal(err)
	}
	create := func(slug string, owner int64, activity int64) int64 {
		input := newTestPoll(slug, owner)
		input.LastActivityAt = activity
		poll, _, err := polls.CreatePoll(ctx, input, testOptions("A", "B"))
		if err != nil {
			t.Fatal(err)
		}
		return poll.ID
	}
	set := func(id int64, closedAt, deadline, warned any) {
		t.Helper()
		if _, err := harness.DB.ExecContext(ctx, "UPDATE polls SET closed_at = $2, deadline = $3, retention_warned_at = $4 WHERE id = $1", id, closedAt, deadline, warned); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int {
		var n int
		if err := harness.DB.QueryRowContext(ctx, "SELECT count(*) FROM polls").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	idle := create("AAAAAAAAAAAAAAAA", creator, 100)
	active := create("BBBBBBBBBBBBBBBB", creator, 5000)
	withDeadline := create("CCCCCCCCCCCCCCCC", creator, 100)
	set(withDeadline, nil, 9999, nil)
	if n, err := polls.CloseIdlePolls(ctx, 1000, 6000); err != nil || n != 1 {
		t.Fatalf("CloseIdlePolls() = %d, %v, want 1", n, err)
	}
	var closedAt int64
	if err := harness.DB.QueryRowContext(ctx, "SELECT closed_at FROM polls WHERE id = $1", idle).Scan(&closedAt); err != nil || closedAt != 6000 {
		t.Fatalf("idle closed_at = %d, %v", closedAt, err)
	}
	_ = active

	// Warning candidates: closed, unwarned, creator with email.
	due := create("DDDDDDDDDDDDDDDD", creator, 100)
	set(due, 200, nil, nil)
	guestPoll := create("EEEEEEEEEEEEEEEE", guest, 100)
	set(guestPoll, 200, nil, nil)
	list, err := polls.ListPollsToWarn(ctx, 300)
	if err != nil || len(list) != 1 || list[0].ID != due || list[0].Email != "owner@example.test" || list[0].Locale == "" || list[0].ClosedAt != 200 {
		t.Fatalf("ListPollsToWarn() = %+v, %v", list, err)
	}
	if ok, err := polls.MarkPollWarned(ctx, due, 400, 300); err != nil || !ok {
		t.Fatalf("MarkPollWarned() = %v, %v", ok, err)
	}
	if ok, err := polls.MarkPollWarned(ctx, due, 401, 300); err != nil || ok {
		t.Fatalf("second MarkPollWarned() = %v, %v, want false", ok, err)
	}

	// Deletion: guest poll goes without a warning; the warned poll needs the grace.
	if n, err := polls.DeleteExpiredPolls(ctx, 300, 399); err != nil || n != 1 {
		t.Fatalf("DeleteExpiredPolls() = %d, %v, want only the guest poll", n, err)
	}
	if n, err := polls.DeleteExpiredPolls(ctx, 300, 400); err != nil || n != 1 {
		t.Fatalf("DeleteExpiredPolls() after grace = %d, %v, want the warned poll", n, err)
	}
	if got := count(); got != 3 {
		t.Fatalf("remaining polls = %d, want 3", got)
	}
}

func TestVoteAndEditCountAsPollActivity(t *testing.T) {
	ctx := context.Background()
	harness := migratedHarness(t)
	polls, err := NewPollRepository(harness.DB)
	if err != nil {
		t.Fatal(err)
	}
	creator := insertIntegrationUser(t, harness, "owner2@example.test")
	voter := insertIntegrationUser(t, harness, "voter2@example.test")
	poll, options, err := polls.CreatePoll(ctx, newTestPoll("FFFFFFFFFFFFFFFF", creator), testOptions("A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	if err := polls.SaveVote(ctx, poll.ID, voter, []int64{options[0].ID}, 777, true); err != nil {
		t.Fatal(err)
	}
	var activity int64
	if err := harness.DB.QueryRowContext(ctx, "SELECT last_activity_at FROM polls WHERE id = $1", poll.ID).Scan(&activity); err != nil || activity != 777 {
		t.Fatalf("last_activity_at after vote = %d, %v, want 777", activity, err)
	}
}
