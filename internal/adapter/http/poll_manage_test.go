package httpadapter

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/tewecske/pollvotr/internal/service"
)

// pollManageStub records the edit and delete calls of pollUseCaseStub.
type pollManageStub struct {
	options []service.PollOption
	findErr error
	editErr error
	edited  *service.PollEdit
	version int64
	deleted bool
	delErr  error
}

func (s *pollUseCaseStub) Options(context.Context, int64, string) (service.Poll, []service.PollOption, error) {
	poll := s.options.poll
	if poll.Slug == "" {
		poll = optionsPoll()
	}
	return poll, s.manage.options, s.manage.findErr
}

func (s *pollUseCaseStub) Edit(_ context.Context, _ int64, _ string, input service.PollEdit, version int64) (service.Poll, error) {
	s.manage.edited, s.manage.version = &input, version
	return optionsPoll(), s.manage.editErr
}

func (s *pollUseCaseStub) Delete(context.Context, int64, string) error {
	s.manage.deleted = true
	return s.manage.delErr
}

const editPath = "/en/p/" + optionsSlug + "/edit"

func TestEditFormListsOptionsWithIDs(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	polls.manage.options = []service.PollOption{{ID: 11, Label: "Pizza"}, {ID: 12, Label: "Sushi"}}
	response := csrfRequest(t, handler, http.MethodGet, editPath, nil, pollSession)
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, `name="option_id" value="11"`) || !strings.Contains(body, `value="Sushi"`) ||
		strings.Count(body, `name="option"`) != 7 || !strings.Contains(body, `name="version" value="3"`) {
		t.Fatalf("edit form = %d, want two stored options plus five spare rows", response.Code)
	}

	if response := csrfRequest(t, handler, http.MethodGet, editPath, nil); response.Code != http.StatusSeeOther {
		t.Errorf("visitor GET = %d, want redirect", response.Code)
	}
	polls.manage.findErr = service.ErrNotPollCreator
	if response := csrfRequest(t, handler, http.MethodGet, editPath, nil, pollSession); response.Code != http.StatusForbidden {
		t.Errorf("other account = %d, want 403", response.Code)
	}
	polls.manage.findErr = service.ErrPollNotFound
	if response := csrfRequest(t, handler, http.MethodGet, editPath, nil, pollSession); response.Code != http.StatusNotFound {
		t.Errorf("unknown poll = %d, want 404", response.Code)
	}
}

func TestEditFormForDatePollShowsSlots(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	polls.options.poll = optionsPoll()
	polls.options.poll.Kind, polls.options.poll.TimeZone = service.PollKindDate, "Europe/Budapest"
	polls.manage.options = []service.PollOption{{ID: 21, SlotDate: "2027-03-01", StartsAt: "18:00"}}
	body := csrfRequest(t, handler, http.MethodGet, editPath, nil, pollSession).Body.String()
	for _, want := range []string{`name="slot_id" value="21"`, `value="2027-03-01"`, `value="18:00"`, "Europe/Budapest"} {
		if !strings.Contains(body, want) {
			t.Errorf("date edit form missing %q", want)
		}
	}
	if strings.Contains(body, `name="time_zone"`) {
		t.Error("date edit form offers the time zone for change")
	}
}

func TestEditSavePassesRows(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	csrf := csrfCookie(t, handler)
	values := url.Values{
		"_csrf": {csrf.Value}, "version": {"3"}, "title": {"New"}, "description": {"D"}, "mode": {"multiple"}, "max_choices": {"2"},
		"option_id": {"11", "", "12"}, "option": {"Pizza", "Soup", ""}, "confirm_removal": {"1"},
	}
	response := csrfRequest(t, handler, http.MethodPost, editPath, values, csrf, pollSession)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/en/p/"+optionsSlug {
		t.Fatalf("edit = %d %q, want redirect to the poll", response.Code, response.Header().Get("Location"))
	}
	got := polls.manage.edited
	if got == nil || polls.manage.version != 3 || got.Title != "New" || !got.MultiSelect || got.MaxChoices != 2 || !got.ConfirmRemoval || len(got.Options) != 3 ||
		got.Options[0].ID != 11 || got.Options[1].ID != 0 || got.Options[1].Label != "Soup" || got.Options[2].ID != 12 || got.Options[2].Label != "" {
		t.Fatalf("edit input = %+v (version %d)", got, polls.manage.version)
	}
}

func TestEditSaveDatePassesSlots(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	polls.options.poll = optionsPoll()
	polls.options.poll.Kind = service.PollKindDate
	csrf := csrfCookie(t, handler)
	values := url.Values{
		"_csrf": {csrf.Value}, "version": {"3"}, "title": {"New"},
		"slot_id": {"21", ""}, "slot_date": {"2027-03-01", "2027-03-02"}, "slot_start": {"18:00", ""}, "slot_end": {"", ""},
	}
	response := csrfRequest(t, handler, http.MethodPost, editPath, values, csrf, pollSession)
	got := polls.manage.edited
	if response.Code != http.StatusSeeOther || got == nil || len(got.Options) != 2 || got.Options[0].ID != 21 ||
		got.Options[0].Slot.Start != "18:00" || got.Options[1].Slot.Date != "2027-03-02" {
		t.Fatalf("date edit = %d, input %+v", response.Code, got)
	}
}

func TestEditSaveFailures(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	csrf := csrfCookie(t, handler)
	values := url.Values{"_csrf": {csrf.Value}, "version": {"3"}, "title": {"New"}, "option_id": {"11"}, "option": {"Pizza"}}

	polls.manage.editErr = service.RemovalConfirmationError{Removed: []service.RemovedOption{{Label: "Pizza", Votes: 3}, {Label: "Soup", Votes: 1}}}
	response := csrfRequest(t, handler, http.MethodPost, editPath, values, csrf, pollSession)
	body := response.Body.String()
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "Pizza (3 votes), Soup (1 vote)") ||
		!strings.Contains(body, `name="confirm_removal"`) || !strings.Contains(body, `value="Pizza"`) {
		t.Fatalf("removal confirmation = %d, want 422 with the list, the checkbox, and the rows", response.Code)
	}

	cases := map[error]struct {
		status int
		text   string
	}{
		service.ErrInvalidPollOptions:     {http.StatusUnprocessableEntity, "Enter 2 to 30 different options"},
		service.ErrMultiVoteExists:        {http.StatusUnprocessableEntity, "cannot become single select"},
		service.ErrOptimisticLockConflict: {http.StatusConflict, "changed in the meantime"},
		service.ErrNotPollCreator:         {http.StatusForbidden, ""},
		service.ErrPollNotFound:           {http.StatusNotFound, ""},
	}
	for err, want := range cases {
		polls.manage.editErr = err
		response := csrfRequest(t, handler, http.MethodPost, editPath, values, csrf, pollSession)
		if response.Code != want.status || !strings.Contains(response.Body.String(), want.text) {
			t.Errorf("edit error %v = %d, want %d containing %q", err, response.Code, want.status, want.text)
		}
	}
}

func TestDeletePollFlow(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	deletePath := "/en/p/" + optionsSlug + "/delete"
	response := csrfRequest(t, handler, http.MethodGet, deletePath, nil, pollSession)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "removes it with all its votes") || polls.manage.deleted {
		t.Fatalf("confirmation page = %d deleted=%v", response.Code, polls.manage.deleted)
	}
	csrf := csrfCookie(t, handler)
	values := url.Values{"_csrf": {csrf.Value}}
	response = csrfRequest(t, handler, http.MethodPost, deletePath, values, csrf, pollSession)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/en/polls" || !polls.manage.deleted {
		t.Fatalf("delete = %d %q deleted=%v", response.Code, response.Header().Get("Location"), polls.manage.deleted)
	}
	polls.manage.delErr = service.ErrNotPollCreator
	if response := csrfRequest(t, handler, http.MethodPost, deletePath, values, csrf, pollSession); response.Code != http.StatusForbidden {
		t.Errorf("other account delete = %d, want 403", response.Code)
	}
	// Without a token the request is rejected before any handler runs.
	polls.manage.deleted, polls.manage.delErr = false, nil
	if response := csrfRequest(t, handler, http.MethodPost, deletePath, nil, pollSession); response.Code == http.StatusSeeOther || polls.manage.deleted {
		t.Errorf("delete without CSRF token = %d deleted=%v, want rejection", response.Code, polls.manage.deleted)
	}
}

func TestCreatePollRateLimited(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	csrf := csrfCookie(t, handler)
	polls.err = service.RateLimitError{RetryAfter: 90e9}
	values := url.Values{"_csrf": {csrf.Value}, "title": {"Lunch?"}, "option": {"A", "B"}}
	response := csrfRequest(t, handler, http.MethodPost, "/en/polls", values, csrf, pollSession)
	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") != "91" || !strings.Contains(response.Body.String(), "too many polls") {
		t.Fatalf("rate limited create = %d retry %q, want 429 with the message", response.Code, response.Header().Get("Retry-After"))
	}
}
