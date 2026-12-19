package httpadapter

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/tewecske/pollvotr/internal/adapter/http/middleware"
	"github.com/tewecske/pollvotr/internal/service"
)

type pollUseCaseStub struct {
	created   service.PollInput
	createdBy int64
	err       error
	mine      service.MyPolls
	options   pollOptionsStub
}

func (s *pollUseCaseStub) Create(_ context.Context, creatorID int64, input service.PollInput) (service.Poll, error) {
	s.created, s.createdBy = input, creatorID
	if s.err != nil {
		return service.Poll{}, s.err
	}
	return service.Poll{ID: 1, Slug: "7XK2M9QRT4VW8B3N", Title: input.Title}, nil
}

func (s *pollUseCaseStub) Mine(context.Context, int64) (service.MyPolls, error) {
	return s.mine, nil
}

type voteUseCaseStub struct {
	view       service.PollView
	viewErr    error
	checkErr   error
	castErr    error
	checked    []service.VoteInput
	cast       []service.VoteInput
	viewedUser service.User
}

func (s *voteUseCaseStub) View(_ context.Context, _ string, viewer service.User) (service.PollView, error) {
	s.viewedUser = viewer
	return s.view, s.viewErr
}

func (s *voteUseCaseStub) Check(_ context.Context, input service.VoteInput) error {
	s.checked = append(s.checked, input)
	return s.checkErr
}

func (s *voteUseCaseStub) Cast(_ context.Context, input service.VoteInput) error {
	s.cast = append(s.cast, input)
	return s.castErr
}

func sampleView() service.PollView {
	options := []service.PollOption{{ID: 11, Label: "Pizza"}, {ID: 12, Label: "Sushi"}}
	return service.PollView{
		Poll:        service.Poll{ID: 1, Slug: "7XK2M9QRT4VW8B3N", Title: "Lunch?", Description: "Pick one", Results: service.PollResultsAfterVote, VoteChange: true},
		Options:     options,
		CanVote:     true,
		NeedsName:   true,
		ShowNames:   true,
		ShowResults: false,
	}
}

func pollTestRouter(t *testing.T) (http.Handler, Dependencies, *pollUseCaseStub, *voteUseCaseStub) {
	t.Helper()
	dependencies := newHTTPTestDependencies(t)
	polls := &pollUseCaseStub{}
	votes := &voteUseCaseStub{view: sampleView()}
	dependencies.Polls, dependencies.Votes = polls, votes
	return NewRouterWithServices(dependencies), dependencies, polls, votes
}

var pollSession = &http.Cookie{Name: middleware.DefaultSessionCookieName, Value: "opaque-session"}

func TestPollRoutesNeedAnAccount(t *testing.T) {
	handler, _, _, _ := pollTestRouter(t)
	for _, path := range []string{"/en/polls", "/en/polls/new"} {
		response := csrfRequest(t, handler, http.MethodGet, path, nil)
		if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/en/" {
			t.Errorf("GET %s = %d %q, want redirect home", path, response.Code, response.Header().Get("Location"))
		}
	}
	csrf := csrfCookie(t, handler)
	response := csrfRequest(t, handler, http.MethodPost, "/en/polls", url.Values{"_csrf": {csrf.Value}, "title": {"x"}}, csrf)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/en/" {
		t.Errorf("POST /en/polls without account = %d %q", response.Code, response.Header().Get("Location"))
	}
}

func TestCreatePollForm(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	response := csrfRequest(t, handler, http.MethodGet, "/en/polls/new", nil, pollSession)
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, `name="title"`) || strings.Count(body, `name="option"`) != 10 {
		t.Fatalf("form = %d, want the create form with ten option inputs", response.Code)
	}

	csrf := csrfCookie(t, handler)
	values := url.Values{"_csrf": {csrf.Value}, "title": {"Lunch?"}, "option": {"Pizza", "Sushi", ""}, "mode": {"multiple"}, "max_choices": {"2"}}
	response = csrfRequest(t, handler, http.MethodPost, "/en/polls", values, csrf, pollSession)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/en/p/7XK2M9QRT4VW8B3N" {
		t.Fatalf("create = %d %q, want redirect to the poll", response.Code, response.Header().Get("Location"))
	}
	if polls.createdBy != 42 || !polls.created.MultiSelect || polls.created.MaxChoices != 2 || len(polls.created.Options) != 3 {
		t.Fatalf("create input = %+v by %d", polls.created, polls.createdBy)
	}
}

func TestCreatePollValidationErrors(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	csrf := csrfCookie(t, handler)
	polls.err = service.ErrInvalidPollOptions
	values := url.Values{"_csrf": {csrf.Value}, "title": {"Lunch?"}, "option": {"Only"}}
	response := csrfRequest(t, handler, http.MethodPost, "/en/polls", values, csrf, pollSession)
	body := response.Body.String()
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "Enter 2 to 30 different options") || !strings.Contains(body, `value="Lunch?"`) || !strings.Contains(body, `value="Only"`) {
		t.Fatalf("invalid options = %d, want 422 with the message and the submitted values", response.Code)
	}

	polls.err = errors.New("boom")
	response = csrfRequest(t, handler, http.MethodPost, "/en/polls", values, csrf, pollSession)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("store failure = %d, want 500", response.Code)
	}

	polls.err = nil
	values.Set("max_choices", "many")
	response = csrfRequest(t, handler, http.MethodPost, "/en/polls", values, csrf, pollSession)
	if polls.created.MaxChoices != -1 {
		t.Fatalf("unparsable maximum passed as %d, want a rejected value", polls.created.MaxChoices)
	}
}

func TestMyPollsPage(t *testing.T) {
	handler, _, polls, _ := pollTestRouter(t)
	polls.mine = service.MyPolls{
		Created: []service.PollSummary{{Poll: service.Poll{Slug: "AAAAAAAAAAAAAAAA", Title: "Mine <b>"}, VoteCount: 3}},
		Voted:   []service.PollSummary{{Poll: service.Poll{Slug: "BBBBBBBBBBBBBBBB", Title: "Theirs"}, Closed: true}},
	}
	response := csrfRequest(t, handler, http.MethodGet, "/en/polls", nil, pollSession)
	body := response.Body.String()
	for _, want := range []string{`href="/en/p/AAAAAAAAAAAAAAAA"`, "Mine &lt;b&gt;", `href="/en/p/BBBBBBBBBBBBBBBB"`, "Closed"} {
		if !strings.Contains(body, want) {
			t.Errorf("My polls missing %q", want)
		}
	}
}

func TestPollPage(t *testing.T) {
	handler, _, _, votes := pollTestRouter(t)

	response := csrfRequest(t, handler, http.MethodGet, "/en/p/7XK2M9QRT4VW8B3N", nil)
	body := response.Body.String()
	for _, want := range []string{"Lunch?", "Pick one", `value="/en/p/7XK2M9QRT4VW8B3N"`, `data-testid="poll-copy-link"`, `name="display_name"`, `type="radio"`, "The results are shown after you vote."} {
		if !strings.Contains(body, want) {
			t.Errorf("anonymous poll page missing %q", want)
		}
	}
	if response.Code != http.StatusOK || votes.viewedUser.ID != 0 {
		t.Fatalf("anonymous view = %d as user %d", response.Code, votes.viewedUser.ID)
	}

	votes.view.Poll.MultiSelect = true
	votes.view.ShowResults = true
	votes.view.Voters = 2
	votes.view.Results = []service.OptionResult{{Option: votes.view.Options[0], Count: 2, Percent: 100, Voters: []string{"Ann", ""}}, {Option: votes.view.Options[1]}}
	body = csrfRequest(t, handler, http.MethodGet, "/en/p/7XK2M9QRT4VW8B3N", nil, pollSession).Body.String()
	for _, want := range []string{`type="checkbox"`, "Voters: 2", "2 (100%)", "Ann", "Unnamed"} {
		if !strings.Contains(body, want) {
			t.Errorf("results page missing %q", want)
		}
	}
	if votes.viewedUser.ID != 42 {
		t.Errorf("signed-in view used user %d, want 42", votes.viewedUser.ID)
	}
}

func TestPollPageUnknownIs404(t *testing.T) {
	handler, _, _, votes := pollTestRouter(t)
	votes.viewErr = service.ErrPollNotFound
	if response := csrfRequest(t, handler, http.MethodGet, "/hu/p/NOPE", nil); response.Code != http.StatusNotFound {
		t.Fatalf("unknown slug = %d, want 404", response.Code)
	}
}

func voteForm(csrf *http.Cookie, extra url.Values) url.Values {
	values := url.Values{"_csrf": {csrf.Value}, "option": {"11"}, "display_name": {"Zoe"}}
	for key, list := range extra {
		values[key] = list
	}
	return values
}

func TestVisitorVoteCreatesGuest(t *testing.T) {
	handler, dependencies, _, votes := pollTestRouter(t)
	guests := &httpGuestCreatorStub{result: service.GuestSessionResult{
		User:    service.User{ID: 77, IsGuest: true},
		Session: service.Session{ID: "guest-session", UserID: 77},
	}}
	dependencies.GuestCreator = guests
	handler = NewRouterWithServices(dependencies)
	csrf := csrfCookie(t, handler)

	response := csrfRequest(t, handler, http.MethodPost, "/en/p/7XK2M9QRT4VW8B3N/vote", voteForm(csrf, nil), csrf)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/en/p/7XK2M9QRT4VW8B3N" {
		t.Fatalf("vote = %d %q, want redirect back to the poll", response.Code, response.Header().Get("Location"))
	}
	if len(votes.cast) != 1 || votes.cast[0].User.ID != 77 || votes.cast[0].DisplayName != "Zoe" || votes.cast[0].OptionIDs[0] != 11 {
		t.Fatalf("cast = %+v, want the new guest's vote", votes.cast)
	}
	var session *http.Cookie
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == middleware.DefaultSessionCookieName {
			session = cookie
		}
	}
	if session == nil || session.Value == "" || session.MaxAge < 0 {
		t.Fatalf("response did not set a session cookie: %+v", response.Result().Cookies())
	}
}

func TestInvalidVoteDoesNotCreateGuest(t *testing.T) {
	handler, dependencies, _, votes := pollTestRouter(t)
	guests := &httpGuestCreatorStub{}
	dependencies.GuestCreator = guests
	handler = NewRouterWithServices(dependencies)
	csrf := csrfCookie(t, handler)
	votes.checkErr = service.ErrDisplayNameRequired

	response := csrfRequest(t, handler, http.MethodPost, "/en/p/7XK2M9QRT4VW8B3N/vote", voteForm(csrf, url.Values{"display_name": {""}}), csrf)
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "Enter your name.") {
		t.Fatalf("vote without name = %d, want 422 with the message", response.Code)
	}
	if guests.lastTheme != "" || len(votes.cast) != 0 {
		t.Fatalf("a guest was created or a vote cast for invalid input")
	}
}

func TestVoteErrors(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		values url.Values
		status int
		text   string
	}{
		{"nothing chosen", service.ErrInvalidBallot, url.Values{"option": {}}, http.StatusUnprocessableEntity, "Choose at least one option."},
		{"several on single select", service.ErrInvalidBallot, url.Values{"option": {"11", "12"}}, http.StatusUnprocessableEntity, "Choose exactly one option."},
		{"too many", service.ErrTooManyChoices, nil, http.StatusUnprocessableEntity, "You can choose at most"},
		{"closed", service.ErrPollClosed, nil, http.StatusConflict, "This poll is closed."},
		{"no changes", service.ErrVoteChangeNotAllowed, nil, http.StatusConflict, "does not allow changing a vote"},
		{"failure", errors.New("boom"), nil, http.StatusInternalServerError, "could not be saved"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler, _, _, votes := pollTestRouter(t)
			csrf := csrfCookie(t, handler)
			votes.castErr = test.err
			response := csrfRequest(t, handler, http.MethodPost, "/en/p/7XK2M9QRT4VW8B3N/vote", voteForm(csrf, test.values), csrf, pollSession)
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.text) {
				t.Fatalf("vote = %d, want %d with %q", response.Code, test.status, test.text)
			}
		})
	}
}

func TestVoteRateLimitedGuestCreation(t *testing.T) {
	handler, dependencies, _, _ := pollTestRouter(t)
	dependencies.GuestCreator = &httpGuestCreatorStub{err: service.RateLimitError{}}
	handler = NewRouterWithServices(dependencies)
	csrf := csrfCookie(t, handler)
	response := csrfRequest(t, handler, http.MethodPost, "/en/p/7XK2M9QRT4VW8B3N/vote", voteForm(csrf, nil), csrf)
	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limited vote = %d, want 429", response.Code)
	}
}

func TestVoteNeedsCSRFToken(t *testing.T) {
	handler, _, _, votes := pollTestRouter(t)
	response := csrfRequest(t, handler, http.MethodPost, "/en/p/7XK2M9QRT4VW8B3N/vote", url.Values{"option": {"11"}}, pollSession)
	if response.Code != http.StatusForbidden || len(votes.cast) != 0 {
		t.Fatalf("vote without CSRF token = %d, want 403 and no vote", response.Code)
	}
}
