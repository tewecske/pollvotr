package httpadapter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/tewecske/pollvotr/internal/service"
)

// pollOptionsStub records the creator-option calls of pollUseCaseStub.
type pollOptionsStub struct {
	poll     service.Poll
	err      error
	findErr  error
	settings service.PollSettings
	version  int64
	updated  bool
	closed   bool
	reopen   *service.ReopenInput
}

func (s *pollUseCaseStub) Settings(context.Context, int64, string) (service.Poll, error) {
	return s.options.poll, s.options.findErr
}

func (s *pollUseCaseStub) UpdateSettings(_ context.Context, _ int64, _ string, settings service.PollSettings, version int64) (service.Poll, error) {
	s.options.settings, s.options.version, s.options.updated = settings, version, true
	return s.options.poll, s.options.err
}

func (s *pollUseCaseStub) Close(context.Context, int64, string) error {
	s.options.closed = true
	return s.options.err
}

func (s *pollUseCaseStub) Reopen(_ context.Context, _ int64, _ string, input service.ReopenInput) error {
	s.options.reopen = &input
	return s.options.err
}

const optionsSlug = "7XK2M9QRT4VW8B3N"

func optionsPoll() service.Poll {
	return service.Poll{ID: 1, Slug: optionsSlug, Title: "Lunch?", Results: service.PollResultsAfterVote, VoteChange: true, Version: 3}
}

func TestCreatePollPassesOptions(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	csrf := csrfCookie(t, handler)
	values := url.Values{
		"_csrf": {csrf.Value}, "title": {"Lunch?"}, "option": {"Pizza", "Sushi"},
		"results": {"after_close"}, "names": {"anonymous"}, "change": {"locked"}, "who": {"signed_in"}, "deadline": {"2030-05-06T07:08"},
	}
	response := csrfRequest(t, handler, http.MethodPost, "/en/polls", values, csrf, pollSession)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("create = %d", response.Code)
	}
	got := polls.created.Settings
	if got.Results != service.PollResultsAfterClose || !got.Anonymous || got.VoteChange || !got.SignedInOnly || got.Deadline == nil || *got.Deadline != 1904281680 {
		t.Fatalf("settings = %+v (deadline %v)", got, got.Deadline)
	}
}

func TestCreatePollOptionErrors(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	csrf := csrfCookie(t, handler)
	values := url.Values{"_csrf": {csrf.Value}, "title": {"Lunch?"}, "option": {"A", "B"}, "results": {"after_vote"}, "deadline": {"soon"}}
	response := csrfRequest(t, handler, http.MethodPost, "/en/polls", values, csrf, pollSession)
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "Enter a deadline in the future") || polls.createdBy != 0 {
		t.Fatalf("bad deadline = %d, want 422 and nothing created", response.Code)
	}
	values.Set("deadline", "")
	polls.err = service.ErrInvalidPollSettings
	response = csrfRequest(t, handler, http.MethodPost, "/en/polls", values, csrf, pollSession)
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "Choose when the results are visible.") {
		t.Fatalf("bad results = %d", response.Code)
	}
}

func TestCreateFormShowsOptions(t *testing.T) {
	handler, _, _, _ := pollTestRouter(t)
	body := csrfRequest(t, handler, http.MethodGet, "/en/polls/new", nil, pollSession).Body.String()
	for _, want := range []string{`name="results"`, `name="names"`, `name="change"`, `name="who"`, `name="deadline"`, "anonymous means not shown"} {
		if !strings.Contains(body, want) {
			t.Errorf("create form missing %q", want)
		}
	}
}

func TestSettingsPage(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	polls.options.poll = optionsPoll()
	polls.options.poll.Anonymous, polls.options.poll.SignedInOnly = true, true
	response := csrfRequest(t, handler, http.MethodGet, "/en/p/"+optionsSlug+"/settings", nil, pollSession)
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, `name="version" value="3"`) || !strings.Contains(body, `value="anonymous" checked`) || !strings.Contains(body, `value="signed_in" checked`) {
		t.Fatalf("settings = %d, want the form with the stored options", response.Code)
	}
	for path, wantStatus := range map[string]int{"/en/p/" + optionsSlug + "/settings": http.StatusSeeOther} {
		if response := csrfRequest(t, handler, http.MethodGet, path, nil); response.Code != wantStatus {
			t.Errorf("visitor GET %s = %d, want %d", path, response.Code, wantStatus)
		}
	}
	polls.options.findErr = service.ErrNotPollCreator
	if response := csrfRequest(t, handler, http.MethodGet, "/en/p/"+optionsSlug+"/settings", nil, pollSession); response.Code != http.StatusForbidden {
		t.Errorf("other account = %d, want 403", response.Code)
	}
	polls.options.findErr = service.ErrPollNotFound
	if response := csrfRequest(t, handler, http.MethodGet, "/en/p/"+optionsSlug+"/settings", nil, pollSession); response.Code != http.StatusNotFound {
		t.Errorf("unknown poll = %d, want 404", response.Code)
	}
}

func TestSettingsSave(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	polls.options.poll = optionsPoll()
	csrf := csrfCookie(t, handler)
	path := "/en/p/" + optionsSlug + "/settings"
	values := url.Values{"_csrf": {csrf.Value}, "version": {"3"}, "results": {"always"}, "names": {"anonymous"}, "change": {"allowed"}, "who": {"anyone"}, "deadline": {""}}
	response := csrfRequest(t, handler, http.MethodPost, path, values, csrf, pollSession)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/en/p/"+optionsSlug {
		t.Fatalf("save = %d %q", response.Code, response.Header().Get("Location"))
	}
	if got := polls.options.settings; got.Results != service.PollResultsAlways || !got.Anonymous || !got.VoteChange || got.SignedInOnly || got.Deadline != nil || polls.options.version != 3 {
		t.Fatalf("saved %+v at version %d", got, polls.options.version)
	}

	failures := []struct {
		name   string
		err    error
		values url.Values
		status int
		text   string
	}{
		{"bad deadline text", nil, url.Values{"deadline": {"tomorrow"}}, http.StatusUnprocessableEntity, "Enter a deadline in the future"},
		{"past deadline", service.ErrInvalidPollDeadline, nil, http.StatusUnprocessableEntity, "Enter a deadline in the future"},
		{"bad results", service.ErrInvalidPollSettings, nil, http.StatusUnprocessableEntity, "Choose when the results are visible."},
		{"stale version", service.ErrOptimisticLockConflict, nil, http.StatusConflict, "changed in the meantime"},
		{"failure", errors.New("boom"), nil, http.StatusInternalServerError, "could not be saved"},
	}
	for _, test := range failures {
		t.Run(test.name, func(t *testing.T) {
			polls.options.err, polls.options.updated = test.err, false
			form := url.Values{}
			for key, list := range values {
				form[key] = list
			}
			for key, list := range test.values {
				form[key] = list
			}
			response := csrfRequest(t, handler, http.MethodPost, path, form, csrf, pollSession)
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.text) {
				t.Fatalf("save = %d, want %d with %q", response.Code, test.status, test.text)
			}
		})
	}

	polls.options.err, polls.options.findErr, polls.options.updated = nil, service.ErrNotPollCreator, false
	if response := csrfRequest(t, handler, http.MethodPost, path, values, csrf, pollSession); response.Code != http.StatusForbidden || polls.options.updated {
		t.Errorf("save by another account = %d, want 403 and no write", response.Code)
	}
	polls.options.findErr, polls.options.updated = nil, false
	if response := csrfRequest(t, handler, http.MethodPost, path, values, csrf); response.Code != http.StatusSeeOther || polls.options.updated {
		t.Errorf("save by a visitor = %d updated %v, want a redirect and no write", response.Code, polls.options.updated)
	}
	values.Del("_csrf")
	if response := csrfRequest(t, handler, http.MethodPost, path, values, csrf, pollSession); response.Code != http.StatusForbidden || polls.options.updated {
		t.Errorf("save without CSRF token = %d updated %v, want 403 and no write", response.Code, polls.options.updated)
	}
}

func TestCloseAndReopenRoutes(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	csrf := csrfCookie(t, handler)
	base := "/en/p/" + optionsSlug
	form := url.Values{"_csrf": {csrf.Value}}

	if response := csrfRequest(t, handler, http.MethodPost, base+"/close", form, csrf, pollSession); response.Code != http.StatusSeeOther || !polls.options.closed {
		t.Fatalf("close = %d closed %v", response.Code, polls.options.closed)
	}
	if response := csrfRequest(t, handler, http.MethodPost, base+"/reopen", form, csrf, pollSession); response.Code != http.StatusSeeOther || polls.options.reopen == nil || polls.options.reopen.ReplaceDeadline {
		t.Fatalf("reopen = %d input %+v", response.Code, polls.options.reopen)
	}
	withDeadline := url.Values{"_csrf": {csrf.Value}, "deadline": {"2031-01-02T03:04"}}
	csrfRequest(t, handler, http.MethodPost, base+"/reopen", withDeadline, csrf, pollSession)
	if in := polls.options.reopen; !in.ReplaceDeadline || in.Deadline == nil || *in.Deadline != 1925089440 {
		t.Fatalf("reopen with deadline = %+v", in)
	}
	empty := url.Values{"_csrf": {csrf.Value}, "deadline": {""}}
	csrfRequest(t, handler, http.MethodPost, base+"/reopen", empty, csrf, pollSession)
	if in := polls.options.reopen; !in.ReplaceDeadline || in.Deadline != nil {
		t.Fatalf("reopen with an empty deadline = %+v, want an explicit none", in)
	}

	failures := []struct {
		err    error
		status int
		text   string
	}{
		{service.ErrNotPollCreator, http.StatusForbidden, ""},
		{service.ErrPollNotFound, http.StatusNotFound, ""},
		{service.ErrPollNotClosed, http.StatusConflict, "not closed"},
		{service.ErrReopenNeedsDeadline, http.StatusUnprocessableEntity, "The deadline has passed"},
		{service.ErrOptimisticLockConflict, http.StatusConflict, "changed in the meantime"},
	}
	for _, test := range failures {
		polls.options.err = test.err
		for _, action := range []string{"/close", "/reopen"} {
			response := csrfRequest(t, handler, http.MethodPost, base+action, form, csrf, pollSession)
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.text) {
				t.Errorf("%s with %v = %d, want %d with %q", action, test.err, response.Code, test.status, test.text)
			}
		}
	}

	polls.options.err, polls.options.closed = nil, false
	if response := csrfRequest(t, handler, http.MethodPost, base+"/close", form, csrf); response.Code != http.StatusSeeOther || polls.options.closed {
		t.Errorf("close by a visitor = %d closed %v, want a redirect and no change", response.Code, polls.options.closed)
	}
	if response := csrfRequest(t, handler, http.MethodPost, base+"/close", url.Values{}, csrf, pollSession); response.Code != http.StatusForbidden || polls.options.closed {
		t.Errorf("close without CSRF token = %d, want 403", response.Code)
	}
}

func TestPollPageManageControls(t *testing.T) {
	handler, _, _, votes := pollTestRouter(t)
	votes.view.IsCreator = true
	body := csrfRequest(t, handler, http.MethodGet, "/en/p/"+optionsSlug, nil, pollSession).Body.String()
	for _, want := range []string{`data-testid="poll-settings-link"`, `data-testid="poll-close"`} {
		if !strings.Contains(body, want) {
			t.Errorf("open poll page missing %q", want)
		}
	}
	if strings.Contains(body, `data-testid="poll-reopen"`) {
		t.Error("open poll page offers reopening")
	}

	deadline := int64(1000)
	votes.view.Closed, votes.view.CanVote, votes.view.Poll.Deadline = true, false, &deadline
	body = csrfRequest(t, handler, http.MethodGet, "/en/p/"+optionsSlug, nil, pollSession).Body.String()
	for _, want := range []string{`data-testid="poll-reopen"`, `name="deadline"`, "1970-01-01 00:16 UTC", `data-testid="poll-closed"`} {
		if !strings.Contains(body, want) {
			t.Errorf("closed poll page missing %q", want)
		}
	}

	votes.view.IsCreator = false
	body = csrfRequest(t, handler, http.MethodGet, "/en/p/"+optionsSlug, nil, pollSession).Body.String()
	if strings.Contains(body, "poll-reopen") || strings.Contains(body, "poll-close\"") || strings.Contains(body, "poll-settings-link") {
		t.Error("a voter sees the creator's controls")
	}
}

func TestSignedInOnlyPage(t *testing.T) {
	handler, _, _, votes := pollTestRouter(t)
	votes.view.Poll.SignedInOnly, votes.view.NeedsSignIn, votes.view.CanVote = true, true, false
	body := csrfRequest(t, handler, http.MethodGet, "/en/p/"+optionsSlug, nil).Body.String()
	if !strings.Contains(body, `data-testid="vote-sign-in"`) || strings.Contains(body, `data-testid="vote-form"`) {
		t.Fatalf("signed-in-only page should offer sign in and no vote form")
	}
}

func TestVoteSignInRequired(t *testing.T) {
	handler, dependencies, _, votes := pollTestRouter(t)
	guests := &httpGuestCreatorStub{}
	dependencies.GuestCreator = guests
	handler = NewRouterWithServices(dependencies)
	csrf := csrfCookie(t, handler)
	votes.checkErr = service.ErrSignInRequired
	response := csrfRequest(t, handler, http.MethodPost, "/en/p/"+optionsSlug+"/vote", voteForm(csrf, nil), csrf)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "Sign in to vote in this poll.") || guests.lastTheme != "" || len(votes.cast) != 0 {
		t.Fatalf("visitor vote = %d, want 403 with no guest and no vote", response.Code)
	}
	votes.checkErr, votes.castErr = nil, service.ErrSignInRequired
	response = csrfRequest(t, handler, http.MethodPost, "/en/p/"+optionsSlug+"/vote", voteForm(csrf, nil), csrf, pollSession)
	if response.Code != http.StatusForbidden {
		t.Fatalf("guest vote = %d, want 403", response.Code)
	}
}

func TestSignInToVoteRemembersThePoll(t *testing.T) {
	handler, _, _, _ := pollTestRouter(t)
	csrf := csrfCookie(t, handler)
	form := url.Values{"_csrf": {csrf.Value}}
	response := csrfRequest(t, handler, http.MethodPost, "/en/p/"+optionsSlug+"/sign-in", form, csrf)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/en/sign-in" {
		t.Fatalf("visitor sign in = %d %q", response.Code, response.Header().Get("Location"))
	}
	var remembered *http.Cookie
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == pollReturnCookieName {
			remembered = cookie
		}
	}
	if remembered == nil || remembered.Value != optionsSlug || !remembered.HttpOnly {
		t.Fatalf("return cookie = %+v", remembered)
	}
	if response := csrfRequest(t, handler, http.MethodPost, "/en/p/NOPE/sign-in", form, csrf); response.Code != http.StatusNotFound {
		t.Fatalf("malformed slug = %d, want 404", response.Code)
	}
}

func TestPollReturnPath(t *testing.T) {
	dependencies := newHTTPTestDependencies(t)
	for cookieValue, want := range map[string]string{optionsSlug: "/p/" + optionsSlug, "7xk2m9qrt4vw8b3n": "/p/" + optionsSlug, "../../evil": "", "": ""} {
		request := httptest.NewRequest(http.MethodGet, "/oauth/sso/callback", nil)
		request.AddCookie(&http.Cookie{Name: pollReturnCookieName, Value: cookieValue})
		recorder := httptest.NewRecorder()
		if got := pollReturnPath(recorder, request, dependencies); got != want {
			t.Errorf("pollReturnPath(%q) = %q, want %q", cookieValue, got, want)
		}
	}
	recorder := httptest.NewRecorder()
	if got := pollReturnPath(recorder, httptest.NewRequest(http.MethodGet, "/", nil), dependencies); got != "" {
		t.Errorf("without a cookie = %q, want none", got)
	}
}
