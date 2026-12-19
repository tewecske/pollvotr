package httpadapter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tewecske/pollvotr/internal/service"
)

type adminPollStub struct {
	page    service.AdminPollPage
	err     error
	actor   service.AdminActionContext
	deleted string
}

func (s *adminPollStub) List(context.Context, int, int) (service.AdminPollPage, error) {
	return s.page, nil
}

func (s *adminPollStub) Delete(_ context.Context, actor service.AdminActionContext, slug string) error {
	s.actor, s.deleted = actor, slug
	return s.err
}

func adminPollFixture() *adminPollStub {
	return &adminPollStub{page: service.AdminPollPage{
		Total: 1, Page: 1, Pages: 1,
		Polls: []service.AdminPollRow{{
			Poll:      service.Poll{ID: 5, Slug: optionsSlug, Title: "Lunch?", CreatorID: 9, CreatedAt: 1700000000},
			VoteCount: 4, CreatorEmail: "owner@example.test",
		}},
	}}
}

func TestAdminPollsListsPolls(t *testing.T) {
	dependencies := adminStubDependencies(t, true)
	dependencies.AdminPolls = adminPollFixture()
	handler := newAdminTestHandler(t, dependencies)
	response := httptest.NewRecorder()
	handler.polls(response, authenticatedRequest(http.MethodGet, "/en/admin/polls", 7, ""))
	body := response.Body.String()
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}
	for _, want := range []string{"Lunch?", "owner@example.test", "2023-11-14 22:13", ">4<", "/en/admin/polls/" + optionsSlug + "/delete", `data-testid="admin-poll-delete"`} {
		if !strings.Contains(body, want) {
			t.Errorf("poll list missing %q", want)
		}
	}
}

func TestAdminPollsRequireAdministrator(t *testing.T) {
	dependencies := adminStubDependencies(t, false)
	stub := adminPollFixture()
	dependencies.AdminPolls = stub
	handler := newAdminTestHandler(t, dependencies)

	response := httptest.NewRecorder()
	handler.polls(response, authenticatedRequest(http.MethodGet, "/en/admin/polls", 7, ""))
	if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), "Lunch?") {
		t.Fatalf("list as non-admin = %d, want 403 without polls", response.Code)
	}
	request := authenticatedRequest(http.MethodPost, "/en/admin/polls/"+optionsSlug+"/delete", 7, "_csrf=token")
	request.SetPathValue("slug", optionsSlug)
	response = httptest.NewRecorder()
	handler.deletePoll(response, request)
	if response.Code != http.StatusForbidden || stub.deleted != "" {
		t.Fatalf("delete as non-admin = %d deleted %q, want 403 and nothing deleted", response.Code, stub.deleted)
	}

	anonymous := httptest.NewRecorder()
	handler.polls(anonymous, httptest.NewRequest(http.MethodGet, "/en/admin/polls", nil))
	if anonymous.Code != http.StatusSeeOther {
		t.Fatalf("list as visitor = %d, want redirect to sign-in", anonymous.Code)
	}
}

func TestAdminPollDelete(t *testing.T) {
	dependencies := adminStubDependencies(t, true)
	stub := adminPollFixture()
	dependencies.AdminPolls = stub
	handler := newAdminTestHandler(t, dependencies)
	request := authenticatedRequest(http.MethodPost, "/en/admin/polls/"+optionsSlug+"/delete", 7, "_csrf=token")
	request.SetPathValue("slug", optionsSlug)
	response := httptest.NewRecorder()
	handler.deletePoll(response, request)
	if response.Code != http.StatusOK || stub.deleted != optionsSlug || stub.actor.ActorID != 7 || !strings.Contains(response.Body.String(), "The poll was deleted.") {
		t.Fatalf("delete = %d slug %q actor %+v", response.Code, stub.deleted, stub.actor)
	}

	stub.err = service.ErrPollNotFound
	response = httptest.NewRecorder()
	handler.deletePoll(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("delete of a missing poll = %d, want 404", response.Code)
	}
}
