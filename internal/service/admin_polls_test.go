package service

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type adminPollRepoStub struct {
	*pollMemory
	votes   int
	deleted []int64
}

func (s *adminPollRepoStub) ListAdminPolls(_ context.Context, limit, offset int) ([]AdminPollRow, int, error) {
	return []AdminPollRow{{Poll: Poll{ID: 1}}}, limit*1000 + offset, nil
}

func (s *adminPollRepoStub) CountVotes(context.Context, int64) (int, error) { return s.votes, nil }

func (s *adminPollRepoStub) DeletePoll(ctx context.Context, id int64) error {
	s.deleted = append(s.deleted, id)
	return s.pollMemory.DeletePoll(ctx, id)
}

type auditCapture struct{ records []AuditRecord }

func (a *auditCapture) Record(_ context.Context, record AuditRecord) error {
	a.records = append(a.records, record)
	return nil
}

func TestAdminPollDeleteIsAudited(t *testing.T) {
	memory := newPollMemory()
	polls, _ := NewPollService(memory)
	poll, err := polls.Create(context.Background(), 9, validPollInput())
	if err != nil {
		t.Fatal(err)
	}
	repo := &adminPollRepoStub{pollMemory: memory, votes: 4}
	audit := &auditCapture{}
	email := "admin@example.test"
	service, err := NewAdminPollService(repo, adminUsersStub{user: User{ID: 7, Email: &email}}, audit)
	if err != nil {
		t.Fatal(err)
	}
	actor := AdminActionContext{ActorID: 7, Origin: "203.0.113.5"}

	if err := service.Delete(context.Background(), AdminActionContext{}, poll.Slug); !errors.Is(err, ErrInvalidAdminQuery) {
		t.Fatalf("Delete without actor = %v, want ErrInvalidAdminQuery", err)
	}
	if err := service.Delete(context.Background(), actor, "bad"); !errors.Is(err, ErrPollNotFound) {
		t.Fatalf("Delete of a bad slug = %v, want ErrPollNotFound", err)
	}
	if len(audit.records) != 0 || len(repo.deleted) != 0 {
		t.Fatal("a refused delete wrote something")
	}
	if err := service.Delete(context.Background(), actor, poll.Slug); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if len(repo.deleted) != 1 || len(audit.records) != 1 {
		t.Fatalf("deleted %v, audit %v; want one each", repo.deleted, audit.records)
	}
	record := audit.records[0]
	if record.Action != AuditActionPollDeleted || record.ActorUserID != 7 || record.ActorEmail != email || record.TargetType != "poll" ||
		record.IP != "203.0.113.5" || !strings.Contains(record.Detail, "Lunch?") || !strings.Contains(record.Detail, "4 votes") {
		t.Fatalf("audit record = %+v", record)
	}
	if strings.Contains(record.Detail, poll.Slug) {
		t.Fatal("audit detail carries the poll link")
	}
}

func TestAdminPollListPaginates(t *testing.T) {
	repo := &adminPollRepoStub{pollMemory: newPollMemory()}
	service, _ := NewAdminPollService(repo, adminUsersStub{}, nil)
	page, err := service.List(context.Background(), 3, 0)
	if err != nil || page.Page != 3 || page.Size != DefaultAuditPageSize || page.Total != DefaultAuditPageSize*1000+2*DefaultAuditPageSize || page.Pages == 0 {
		t.Fatalf("List() = %+v, %v; want page 3 at the default size", page, err)
	}
	if _, err := NewAdminPollService(nil, adminUsersStub{}, nil); !errors.Is(err, ErrNilAdminPollRepository) {
		t.Fatalf("nil repository error = %v", err)
	}
}

type adminUsersStub struct {
	UserRepository
	user User
}

func (s adminUsersStub) FindUserByID(context.Context, int64) (User, error) { return s.user, nil }
