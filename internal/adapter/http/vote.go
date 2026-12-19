package httpadapter

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/tewecske/pollvotr/internal/locale"
	"github.com/tewecske/pollvotr/internal/service"
)

// PollPageView is the shared poll page state.
type PollPageView struct {
	View        service.PollView
	ShareURL    string
	VoteURL     string
	Chosen      map[int64]bool
	DisplayName string
	Multiple    bool
	Hint        string
	Results     []PollResultView
	Total       string
	// HiddenMessage explains why the results are not shown yet.
	HiddenMessage string
	IsGuest       bool
	// Deadline is the deadline in UTC, empty when there is none.
	Deadline string
	// SignInURL starts "Sign in to vote"; SettingsURL, CloseURL, and ReopenURL
	// are the creator's controls.
	SignInURL   string
	SettingsURL string
	CloseURL    string
	ReopenURL   string
	// DeadlinePassed asks the reopen form for a new deadline.
	DeadlinePassed bool
}

// PollResultView is one option's result row.
type PollResultView struct {
	Label   string
	Count   string
	Chosen  bool
	Voters  []string
	Percent int
}

func (h *pollHandler) show(writer http.ResponseWriter, request *http.Request) {
	h.renderPoll(writer, request, voteRender{status: http.StatusOK})
}

// voteRender carries what a poll page re-render needs after a failed vote.
type voteRender struct {
	status      int
	alerts      []Alert
	form        FormData
	chosen      []int64
	displayName string
	user        *service.User
}

func (h *pollHandler) renderPoll(writer http.ResponseWriter, request *http.Request, again voteRender) {
	language := recoveryLanguage(request)
	if h.dependencies.Votes == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	var user service.User
	if again.user != nil {
		user = *again.user
	} else if current, ok := h.auth.currentUser(request); ok {
		user = current
	}
	view, err := h.dependencies.Votes.View(request.Context(), request.PathValue("slug"), user)
	if errors.Is(err, service.ErrPollNotFound) {
		_ = h.renderer.RenderState(writer, request, language, PageStateNotFound)
		return
	}
	if err != nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	page := h.page(request, language, user, "poll", "", "")
	page.Title = view.Poll.Title + " | Pollvotr"
	page.Heading = view.Poll.Title
	page.Description = view.Poll.Description
	page.Alerts = again.alerts
	page.Form = again.form
	page.GuestBanner = user.IsGuest
	slugPath := "/p/" + view.Poll.Slug
	pollPage := &PollPageView{
		View:     view,
		ShareURL: mustLocalePath(language, slugPath),
		VoteURL:  mustLocalePath(language, slugPath+"/vote"),
		Chosen:   map[int64]bool{},
		Multiple: view.Poll.MultiSelect,
		IsGuest:  user.IsGuest,

		SignInURL:   mustLocalePath(language, slugPath+"/sign-in"),
		SettingsURL: mustLocalePath(language, slugPath+"/settings"),
		CloseURL:    mustLocalePath(language, slugPath+"/close"),
		ReopenURL:   mustLocalePath(language, slugPath+"/reopen"),
	}
	if deadline := view.Poll.Deadline; deadline != nil {
		pollPage.Deadline = time.Unix(*deadline, 0).UTC().Format("2006-01-02 15:04 UTC")
		pollPage.DeadlinePassed = view.Closed && *deadline <= time.Now().Unix()
	}
	choices := view.MyChoices
	if again.chosen != nil {
		choices = again.chosen
	}
	for _, id := range choices {
		pollPage.Chosen[id] = true
	}
	pollPage.DisplayName = again.displayName
	switch {
	case !view.Poll.MultiSelect:
		pollPage.Hint = page.Labels["votes_form_single_hint"]
	case view.Poll.MaxChoices > 0:
		pollPage.Hint = h.auth.translateWith(language, "votes.form.max_hint", map[string]string{"max": strconv.Itoa(view.Poll.MaxChoices)})
	default:
		pollPage.Hint = page.Labels["votes_form_multi_hint"]
	}
	if view.ShowResults {
		pollPage.Total = h.auth.translateWith(language, "votes.results.total", map[string]string{"count": strconv.Itoa(view.Voters)})
		for _, result := range view.Results {
			pollPage.Results = append(pollPage.Results, PollResultView{
				Label:   result.Option.Label,
				Count:   h.auth.translateWith(language, "votes.results.votes", map[string]string{"count": strconv.Itoa(result.Count), "percent": strconv.Itoa(result.Percent)}),
				Percent: result.Percent,
				Chosen:  result.Chosen,
				Voters:  result.Voters,
			})
		}
	} else if view.Poll.Results == service.PollResultsAfterClose {
		pollPage.HiddenMessage = page.Labels["votes_results_hidden_after_close"]
	} else {
		pollPage.HiddenMessage = page.Labels["votes_results_hidden_after_vote"]
	}
	page.Poll = pollPage
	h.render(writer, request, page, max(again.status, http.StatusOK))
}

func (h *pollHandler) vote(writer http.ResponseWriter, request *http.Request) {
	language := recoveryLanguage(request)
	if h.dependencies.Votes == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	_ = request.ParseForm()
	var chosen []int64
	for _, text := range request.PostForm["option"] {
		if id, err := strconv.ParseInt(text, 10, 64); err == nil {
			chosen = append(chosen, id)
		} else {
			chosen = append(chosen, 0)
		}
	}
	name := request.PostFormValue("display_name")
	input := service.VoteInput{Slug: request.PathValue("slug"), OptionIDs: chosen, DisplayName: name}
	user, signedIn := h.auth.currentUser(request)
	input.User = user

	fail := func(err error, account *service.User) {
		again := voteRender{status: http.StatusUnprocessableEntity, chosen: chosen, displayName: name, user: account}
		message := ""
		switch {
		case errors.Is(err, service.ErrPollNotFound):
			_ = h.renderer.RenderState(writer, request, language, PageStateNotFound)
			return
		case errors.Is(err, service.ErrDisplayNameRequired):
			message = "votes.error.name"
			again.form = FormData{Submitted: true, Errors: []FieldError{{Field: "vote-name", Message: h.auth.translate(language, message)}}}
		case errors.Is(err, service.ErrTooManyChoices):
			again.alerts = []Alert{{Level: "error", Message: h.tooMany(language, request)}}
		case errors.Is(err, service.ErrInvalidBallot):
			message = "votes.error.none"
			again.alerts = []Alert{{Level: "error", Message: h.auth.translate(language, h.ballotMessage(request))}}
		case errors.Is(err, service.ErrSignInRequired):
			again.status = http.StatusForbidden
			again.alerts = []Alert{{Level: "error", Message: h.auth.translate(language, "votes.error.sign_in")}}
		case errors.Is(err, service.ErrPollClosed):
			again.status = http.StatusConflict
			again.alerts = []Alert{{Level: "error", Message: h.auth.translate(language, "votes.error.closed")}}
		case errors.Is(err, service.ErrVoteChangeNotAllowed):
			again.status = http.StatusConflict
			again.alerts = []Alert{{Level: "error", Message: h.auth.translate(language, "votes.error.changes")}}
		default:
			again.status = http.StatusInternalServerError
			again.alerts = []Alert{{Level: "error", Message: h.auth.translate(language, "votes.error.generic")}}
		}
		h.renderPoll(writer, request, again)
	}

	if !signedIn {
		// Reject bad input before creating a guest account for it.
		if err := h.dependencies.Votes.Check(request.Context(), input); err != nil {
			fail(err, nil)
			return
		}
		if h.dependencies.GuestCreator == nil || h.dependencies.SessionCookie == nil {
			renderSimpleError(writer, request, http.StatusInternalServerError)
			return
		}
		result, err := h.dependencies.GuestCreator.Create(request.Context(), requestOrigin(request), "light")
		if errors.Is(err, service.ErrRateLimited) {
			h.renderPoll(writer, request, voteRender{
				status: http.StatusTooManyRequests, chosen: chosen, displayName: name,
				alerts: []Alert{{Level: "error", Message: h.auth.translate(language, "votes.error.rate_limited")}},
			})
			return
		}
		if err != nil {
			renderSimpleError(writer, request, http.StatusInternalServerError)
			return
		}
		if err := replaceSession(writer, request, h.dependencies, result.Session.ID); err != nil {
			renderSimpleError(writer, request, http.StatusInternalServerError)
			return
		}
		input.User = result.User
		user = result.User
	}
	if err := h.dependencies.Votes.Cast(request.Context(), input); err != nil {
		fail(err, &user)
		return
	}
	redirectLocalized(writer, request, language, "/p/"+request.PathValue("slug"))
}

// ballotMessage picks the message for a vote with no or too few options.
func (h *pollHandler) ballotMessage(request *http.Request) string {
	if len(request.PostForm["option"]) > 1 {
		return "votes.error.single"
	}
	return "votes.error.none"
}

func (h *pollHandler) tooMany(language locale.Code, request *http.Request) string {
	max := ""
	if view, err := h.dependencies.Votes.View(request.Context(), request.PathValue("slug"), service.User{}); err == nil {
		max = strconv.Itoa(view.Poll.MaxChoices)
	}
	return h.auth.translateWith(language, "votes.error.too_many", map[string]string{"max": max})
}
