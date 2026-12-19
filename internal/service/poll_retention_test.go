package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tewecske/pollvotr/internal/locale"
)

type retentionFakePoll struct {
	id           int64
	slug, title  string
	email, lang  string
	closedAt     *int64
	deadline     *int64
	lastActivity int64
	warnedAt     *int64
}

func (p *retentionFakePoll) closeTime() (int64, bool) {
	switch {
	case p.closedAt != nil && p.deadline != nil:
		return min(*p.closedAt, *p.deadline), true
	case p.closedAt != nil:
		return *p.closedAt, true
	case p.deadline != nil:
		return *p.deadline, true
	}
	return 0, false
}

// retentionFake mirrors the SQL rules of the PostgreSQL adapter.
type retentionFake struct{ polls []*retentionFakePoll }

func (f *retentionFake) CloseIdlePolls(_ context.Context, idleBefore, now int64) (int, error) {
	count := 0
	for _, p := range f.polls {
		if p.closedAt == nil && p.deadline == nil && p.lastActivity < idleBefore {
			p.closedAt = &now
			count++
		}
	}
	return count, nil
}

func (f *retentionFake) ListPollsToWarn(_ context.Context, closedBefore int64) ([]RetentionPoll, error) {
	var out []RetentionPoll
	for _, p := range f.polls {
		if at, ok := p.closeTime(); ok && at <= closedBefore && p.warnedAt == nil && p.email != "" {
			out = append(out, RetentionPoll{ID: p.id, Slug: p.slug, Title: p.title, ClosedAt: at, Email: p.email, Locale: p.lang})
		}
	}
	return out, nil
}

func (f *retentionFake) MarkPollWarned(_ context.Context, id, warnedAt, closedBefore int64) (bool, error) {
	for _, p := range f.polls {
		if at, ok := p.closeTime(); p.id == id && p.warnedAt == nil && ok && at <= closedBefore {
			p.warnedAt = &warnedAt
			return true, nil
		}
	}
	return false, nil
}

func (f *retentionFake) DeleteExpiredPolls(_ context.Context, closedBefore, warnedBefore int64) (int, error) {
	kept, count := f.polls[:0:0], 0
	for _, p := range f.polls {
		at, ok := p.closeTime()
		if ok && at <= closedBefore && (p.email == "" || (p.warnedAt != nil && *p.warnedAt <= warnedBefore)) {
			count++
			continue
		}
		kept = append(kept, p)
	}
	f.polls = kept
	return count, nil
}

type retentionMail struct {
	sent []Mail
	fail bool
}

func (m *retentionMail) Send(_ context.Context, mail Mail) error {
	if m.fail {
		return errors.New("relay down")
	}
	m.sent = append(m.sent, mail)
	return nil
}

func newRetentionHarness(t *testing.T) (*PollRetentionService, *retentionFake, *retentionMail, *time.Time) {
	t.Helper()
	catalogs, err := locale.LoadEmbeddedCatalogs()
	if err != nil {
		t.Fatal(err)
	}
	repo, mail := &retentionFake{}, &retentionMail{}
	svc, err := NewPollRetentionService(repo, mail, catalogs, "https://poll.example.test/")
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return clock }
	return svc, repo, mail, &clock
}

func ptr(v int64) *int64 { return &v }

func TestPollRetentionRejectsMissingCollaborators(t *testing.T) {
	if _, err := NewPollRetentionService(nil, &retentionMail{}, nil, ""); !errors.Is(err, ErrInvalidPollRetentionConfig) {
		t.Fatalf("error = %v", err)
	}
}

func TestPollRetentionClosesIdleOpenPollsOnly(t *testing.T) {
	svc, repo, _, clock := newRetentionHarness(t)
	old := clock.AddDate(-1, 0, -1).Unix()
	recent := clock.AddDate(0, -11, 0).Unix()
	repo.polls = []*retentionFakePoll{
		{id: 1, slug: "A", lastActivity: old},
		{id: 2, slug: "B", lastActivity: recent},
		{id: 3, slug: "C", lastActivity: old, deadline: ptr(clock.Add(time.Hour).Unix())},
	}
	count, err := svc.Run(context.Background())
	if err != nil || count != 1 {
		t.Fatalf("Run() = %d, %v, want 1", count, err)
	}
	if repo.polls[0].closedAt == nil || *repo.polls[0].closedAt != clock.Unix() {
		t.Fatal("idle poll was not closed now")
	}
	if repo.polls[1].closedAt != nil || repo.polls[2].closedAt != nil {
		t.Fatal("active or deadline poll was closed")
	}
}

func TestPollRetentionWarnsAtElevenMonthsWithLanguageAndLink(t *testing.T) {
	svc, repo, mail, clock := newRetentionHarness(t)
	closed := clock.AddDate(0, -11, 0).Unix()
	repo.polls = []*retentionFakePoll{
		{id: 1, slug: "7XK2M9QRT4VW8B3N", title: "Lunch?", email: "a@example.test", lang: "hu", closedAt: ptr(closed)},
		{id: 2, slug: "B", title: "Fresh", email: "b@example.test", closedAt: ptr(closed + 86400)},
	}
	count, err := svc.Run(context.Background())
	if err != nil || count != 1 || len(mail.sent) != 1 {
		t.Fatalf("Run() = %d, %v, mails %d", count, err, len(mail.sent))
	}
	sent := mail.sent[0]
	if sent.To != "a@example.test" || !strings.Contains(sent.TextBody, "https://poll.example.test/hu/p/7XK2M9QRT4VW8B3N") {
		t.Fatalf("mail = %+v", sent)
	}
	wantDate := time.Unix(closed, 0).UTC().AddDate(1, 0, 0).Format(time.DateOnly)
	if !strings.Contains(sent.Subject, wantDate) || !strings.Contains(sent.Subject, "Lunch?") || !strings.Contains(sent.Subject, "szavazásod") {
		t.Fatalf("subject = %q, want hu with %s", sent.Subject, wantDate)
	}
	if repo.polls[0].warnedAt == nil || repo.polls[1].warnedAt != nil {
		t.Fatal("warning recorded on the wrong polls")
	}
	// A second run does not mail again.
	if _, err := svc.Run(context.Background()); err != nil || len(mail.sent) != 1 {
		t.Fatalf("second run mails = %d, %v", len(mail.sent), err)
	}
}

func TestPollRetentionNoDeletionBeforeGraceAfterWarning(t *testing.T) {
	svc, repo, mail, clock := newRetentionHarness(t)
	// Closed 13 months ago and never warned: warn now, keep for 25 days.
	repo.polls = []*retentionFakePoll{{id: 1, slug: "A", title: "T", email: "a@example.test", closedAt: ptr(clock.AddDate(0, -13, 0).Unix())}}
	if _, err := svc.Run(context.Background()); err != nil || len(repo.polls) != 1 || len(mail.sent) != 1 {
		t.Fatalf("first run: polls %d mails %d err %v", len(repo.polls), len(mail.sent), err)
	}
	if !strings.Contains(mail.sent[0].Subject, clock.Add(PollWarningGrace).Format(time.DateOnly)) {
		t.Fatalf("late warning must name the grace date, got %q", mail.sent[0].Subject)
	}
	*clock = clock.Add(PollWarningGrace - time.Hour)
	if _, err := svc.Run(context.Background()); err != nil || len(repo.polls) != 1 {
		t.Fatalf("deleted before the grace period: %d, %v", len(repo.polls), err)
	}
	*clock = clock.Add(2 * time.Hour)
	count, err := svc.Run(context.Background())
	if err != nil || count != 1 || len(repo.polls) != 0 {
		t.Fatalf("after grace: count %d polls %d err %v", count, len(repo.polls), err)
	}
}

func TestPollRetentionDeletesGuestPollsWithoutWarning(t *testing.T) {
	svc, repo, mail, clock := newRetentionHarness(t)
	repo.polls = []*retentionFakePoll{
		{id: 1, slug: "G", closedAt: ptr(clock.AddDate(-1, 0, 0).Unix())},
		{id: 2, slug: "H", closedAt: ptr(clock.AddDate(0, -6, 0).Unix())},
	}
	count, err := svc.Run(context.Background())
	if err != nil || count != 1 || len(repo.polls) != 1 || repo.polls[0].slug != "H" || len(mail.sent) != 0 {
		t.Fatalf("count %d polls %d mails %d err %v", count, len(repo.polls), len(mail.sent), err)
	}
}

func TestPollRetentionMailFailureRetriesNextRun(t *testing.T) {
	svc, repo, mail, clock := newRetentionHarness(t)
	repo.polls = []*retentionFakePoll{{id: 1, slug: "A", title: "T", email: "a@example.test", closedAt: ptr(clock.AddDate(0, -12, 0).Unix())}}
	mail.fail = true
	if _, err := svc.Run(context.Background()); err == nil || strings.Contains(err.Error(), "a@example.test") {
		t.Fatalf("Run() error = %v, want a safe failure", err)
	}
	if repo.polls[0].warnedAt != nil || len(repo.polls) != 1 {
		t.Fatal("failed mail must not record a warning or allow deletion")
	}
	*clock = clock.Add(PollWarningGrace + time.Hour) // still never deleted without a recorded warning
	if _, err := svc.Run(context.Background()); err == nil || len(repo.polls) != 1 {
		t.Fatalf("still failing: err %v polls %d", err, len(repo.polls))
	}
	mail.fail = false
	if _, err := svc.Run(context.Background()); err != nil || len(mail.sent) != 1 || repo.polls[0].warnedAt == nil {
		t.Fatalf("retry: err %v mails %d", err, len(mail.sent))
	}
}

func TestPollRetentionDeadlineCountsAsClosing(t *testing.T) {
	svc, repo, mail, clock := newRetentionHarness(t)
	repo.polls = []*retentionFakePoll{{id: 1, slug: "A", title: "T", email: "a@example.test", deadline: ptr(clock.AddDate(0, -11, 0).Unix())}}
	if _, err := svc.Run(context.Background()); err != nil || len(mail.sent) != 1 {
		t.Fatalf("mails %d, %v", len(mail.sent), err)
	}
}

func TestPollRetentionReopenedPollIsKept(t *testing.T) {
	svc, repo, mail, clock := newRetentionHarness(t)
	poll := &retentionFakePoll{id: 1, slug: "A", title: "T", email: "a@example.test", closedAt: ptr(clock.AddDate(0, -11, 0).Unix())}
	repo.polls = []*retentionFakePoll{poll}
	if _, err := svc.Run(context.Background()); err != nil || poll.warnedAt == nil {
		t.Fatalf("warn: %v", err)
	}
	// Reopening clears the close and the warning (PollService.Reopen).
	poll.closedAt, poll.warnedAt, poll.lastActivity = nil, nil, clock.Unix()
	*clock = clock.AddDate(0, 2, 0)
	if _, err := svc.Run(context.Background()); err != nil || len(repo.polls) != 1 || len(mail.sent) != 1 {
		t.Fatalf("reopened poll: polls %d mails %d err %v", len(repo.polls), len(mail.sent), err)
	}
}

func TestPollRetentionDeletesOneYearAfterCloseOnceWarned(t *testing.T) {
	svc, repo, mail, clock := newRetentionHarness(t)
	closedAt := clock.AddDate(0, -11, 0)
	repo.polls = []*retentionFakePoll{{id: 1, slug: "A", title: "T", email: "a@example.test", closedAt: ptr(closedAt.Unix())}}
	if _, err := svc.Run(context.Background()); err != nil || len(mail.sent) != 1 {
		t.Fatal(err)
	}
	*clock = closedAt.AddDate(1, 0, 1)
	if count, err := svc.Run(context.Background()); err != nil || count != 1 || len(repo.polls) != 0 {
		t.Fatalf("count %d polls %d err %v", count, len(repo.polls), err)
	}
}
