package httpadapter

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tewecske/pollvotr/internal/locale"
	"github.com/tewecske/pollvotr/internal/service"
)

const (
	// deadlineLayout is the value format of an HTML datetime-local input; the
	// deadline is read and shown in UTC.
	deadlineLayout = "2006-01-02T15:04"
	// pollReturnCookieName remembers the poll to return to after signing in.
	pollReturnCookieName = "pollvotr_return"
)

// registerPollOptionRoutes registers the creator's settings, closing and
// reopening, and the "Sign in to vote" start.
func registerPollOptionRoutes(mux *http.ServeMux, polls *pollHandler) {
	for _, prefix := range localizedPrefixes() {
		mux.HandleFunc("GET "+prefix+"/p/{slug}/settings", polls.settingsForm)
		mux.HandleFunc("POST "+prefix+"/p/{slug}/settings", polls.settingsSave)
		mux.HandleFunc("POST "+prefix+"/p/{slug}/close", polls.closePoll)
		mux.HandleFunc("POST "+prefix+"/p/{slug}/reopen", polls.reopenPoll)
		mux.HandleFunc("POST "+prefix+"/p/{slug}/sign-in", polls.signInToVote)
	}
}

// parsePollSettings reads the creator options from a submitted form. The
// returned values repopulate the form; a bad deadline reports false.
func parsePollSettings(request *http.Request) (service.PollSettings, map[string]string, bool) {
	values := map[string]string{
		"results":  request.PostFormValue("results"),
		"names":    request.PostFormValue("names"),
		"change":   request.PostFormValue("change"),
		"who":      request.PostFormValue("who"),
		"deadline": strings.TrimSpace(request.PostFormValue("deadline")),
	}
	settings := service.PollSettings{
		Results:      values["results"],
		Anonymous:    values["names"] == "anonymous",
		VoteChange:   values["change"] != "locked",
		SignedInOnly: values["who"] == "signed_in",
	}
	deadline, ok := parseDeadline(values["deadline"])
	settings.Deadline = deadline
	return settings, values, ok
}

// parseDeadline reads a datetime-local value as UTC; empty means none.
func parseDeadline(text string) (*int64, bool) {
	if text == "" {
		return nil, true
	}
	parsed, err := time.ParseInLocation(deadlineLayout, text, time.UTC)
	if err != nil {
		return nil, false
	}
	unix := parsed.Unix()
	return &unix, true
}

func formatDeadline(deadline *int64) string {
	if deadline == nil {
		return ""
	}
	return time.Unix(*deadline, 0).UTC().Format(deadlineLayout)
}

// settingsError maps a settings failure to the message and field to show.
func settingsError(err error) (message, field string, status int) {
	switch {
	case errors.Is(err, service.ErrInvalidPollSettings):
		return "polls.error.settings", "poll-results", http.StatusUnprocessableEntity
	case errors.Is(err, service.ErrInvalidPollDeadline):
		return "polls.error.deadline", "poll-deadline", http.StatusUnprocessableEntity
	case service.IsWriteConflict(err):
		return "polls.error.conflict", "", http.StatusConflict
	default:
		return "polls.error.generic", "", http.StatusInternalServerError
	}
}

// creatorPage resolves the account and answers the common failures of a
// creator-only action; it reports whether the handler may continue.
func (h *pollHandler) creatorFailure(writer http.ResponseWriter, request *http.Request, language locale.Code, err error) bool {
	switch {
	case errors.Is(err, service.ErrPollNotFound):
		_ = h.renderer.RenderState(writer, request, language, PageStateNotFound)
	case errors.Is(err, service.ErrNotPollCreator):
		_ = h.renderer.RenderState(writer, request, language, PageStateAccessDenied)
	default:
		return false
	}
	return true
}

func (h *pollHandler) settingsForm(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.requireAccount(writer, request)
	if !ok {
		return
	}
	if h.dependencies.Polls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	poll, err := h.dependencies.Polls.Settings(request.Context(), user.ID, request.PathValue("slug"))
	if err != nil {
		if !h.creatorFailure(writer, request, language, err) {
			renderSimpleError(writer, request, http.StatusInternalServerError)
		}
		return
	}
	names, change, who := "shown", "allowed", "anyone"
	if poll.Anonymous {
		names = "anonymous"
	}
	if !poll.VoteChange {
		change = "locked"
	}
	if poll.SignedInOnly {
		who = "signed_in"
	}
	form := FormData{Submitted: true, Values: map[string]string{
		"results": poll.Results, "names": names, "change": change, "who": who, "deadline": formatDeadline(poll.Deadline),
	}}
	h.renderSettings(writer, request, language, user, poll, form, http.StatusOK, nil)
}

func (h *pollHandler) settingsSave(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.requireAccount(writer, request)
	if !ok {
		return
	}
	if h.dependencies.Polls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	_ = request.ParseForm()
	slug := request.PathValue("slug")
	settings, values, deadlineOK := parsePollSettings(request)
	current, err := h.dependencies.Polls.Settings(request.Context(), user.ID, slug)
	if err != nil {
		if !h.creatorFailure(writer, request, language, err) {
			renderSimpleError(writer, request, http.StatusInternalServerError)
		}
		return
	}
	version, err := strconv.ParseInt(request.PostFormValue("version"), 10, 64)
	if err != nil {
		version = -1
	}
	form := FormData{Submitted: true, Values: values}
	if !deadlineOK {
		err = service.ErrInvalidPollDeadline
	} else {
		_, err = h.dependencies.Polls.UpdateSettings(request.Context(), user.ID, slug, settings, version)
	}
	if err != nil {
		if h.creatorFailure(writer, request, language, err) {
			return
		}
		message, field, status := settingsError(err)
		if field != "" {
			form.Errors = []FieldError{{Field: field, Message: h.auth.translate(language, message)}}
		}
		alerts := []Alert{{Level: "error", Message: h.auth.translate(language, message)}}
		h.renderSettings(writer, request, language, user, current, form, status, alerts)
		return
	}
	redirectLocalized(writer, request, language, "/p/"+current.Slug)
}

func (h *pollHandler) renderSettings(writer http.ResponseWriter, request *http.Request, language locale.Code, user service.User, poll service.Poll, form FormData, status int, alerts []Alert) {
	page := h.page(request, language, user, "poll-settings", "polls.settings.title", "polls.settings.heading")
	page.Form = form
	page.Alerts = alerts
	page.PollForm = &PollFormView{
		Action:  mustLocalePath(language, "/p/"+poll.Slug+"/settings"),
		Version: strconv.FormatInt(poll.Version, 10),
		BackURL: mustLocalePath(language, "/p/"+poll.Slug),
	}
	h.render(writer, request, page, status)
}

func (h *pollHandler) closePoll(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.requireAccount(writer, request)
	if !ok {
		return
	}
	if h.dependencies.Polls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	if err := h.dependencies.Polls.Close(request.Context(), user.ID, request.PathValue("slug")); err != nil {
		h.manageFailure(writer, request, language, err)
		return
	}
	redirectLocalized(writer, request, language, "/p/"+request.PathValue("slug"))
}

func (h *pollHandler) reopenPoll(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.requireAccount(writer, request)
	if !ok {
		return
	}
	if h.dependencies.Polls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	_ = request.ParseForm()
	input := service.ReopenInput{ReplaceDeadline: request.PostForm.Has("deadline")}
	if input.ReplaceDeadline {
		deadline, deadlineOK := parseDeadline(strings.TrimSpace(request.PostFormValue("deadline")))
		if !deadlineOK {
			h.manageFailure(writer, request, language, service.ErrInvalidPollDeadline)
			return
		}
		input.Deadline = deadline
	}
	if err := h.dependencies.Polls.Reopen(request.Context(), user.ID, request.PathValue("slug"), input); err != nil {
		h.manageFailure(writer, request, language, err)
		return
	}
	redirectLocalized(writer, request, language, "/p/"+request.PathValue("slug"))
}

// manageFailure answers a failed close or reopen by showing the poll page with
// the reason.
func (h *pollHandler) manageFailure(writer http.ResponseWriter, request *http.Request, language locale.Code, err error) {
	if h.creatorFailure(writer, request, language, err) {
		return
	}
	message, status := "polls.error.generic", http.StatusInternalServerError
	switch {
	case errors.Is(err, service.ErrPollNotClosed):
		message, status = "polls.error.not_closed", http.StatusConflict
	case errors.Is(err, service.ErrReopenNeedsDeadline):
		message, status = "polls.error.reopen_deadline", http.StatusUnprocessableEntity
	case errors.Is(err, service.ErrInvalidPollDeadline):
		message, status = "polls.error.deadline", http.StatusUnprocessableEntity
	case service.IsWriteConflict(err):
		message, status = "polls.error.conflict", http.StatusConflict
	}
	h.renderPoll(writer, request, voteRender{status: status, alerts: []Alert{{Level: "error", Message: h.auth.translate(language, message)}}})
}

// signInToVote remembers the poll and sends a guest through the guest upgrade,
// or a visitor to the sign-in page; the sign-in callback returns to the poll.
func (h *pollHandler) signInToVote(writer http.ResponseWriter, request *http.Request) {
	language := recoveryLanguage(request)
	slug, ok := service.NormalizePollSlug(request.PathValue("slug"))
	if !ok || h.dependencies.SessionCookie == nil {
		_ = h.renderer.RenderState(writer, request, language, PageStateNotFound)
		return
	}
	http.SetCookie(writer, &http.Cookie{
		Name:     pollReturnCookieName,
		Value:    slug,
		Path:     "/",
		MaxAge:   int(service.DefaultOAuthStateLifetime / time.Second),
		HttpOnly: true,
		Secure:   h.dependencies.SessionCookie.Secure(),
		SameSite: http.SameSiteLaxMode,
	})
	route := "/sign-in"
	if user, signedIn := h.auth.currentUser(request); signedIn && user.IsGuest {
		route = "/guest/upgrade"
	}
	redirectLocalized(writer, request, language, route)
}

// pollReturnPath returns the poll page to go back to after signing in, and
// clears the remembered poll. It is "" when none was remembered.
func pollReturnPath(writer http.ResponseWriter, request *http.Request, dependencies Dependencies) string {
	cookie, err := request.Cookie(pollReturnCookieName)
	if err != nil {
		return ""
	}
	http.SetCookie(writer, &http.Cookie{
		Name:     pollReturnCookieName,
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   dependencies.SessionCookie.Secure(),
		SameSite: http.SameSiteLaxMode,
	})
	slug, ok := service.NormalizePollSlug(cookie.Value)
	if !ok {
		return ""
	}
	return "/p/" + slug
}
