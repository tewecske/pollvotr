package httpadapter

import (
	"errors"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/tewecske/pollvotr/internal/locale"
	"github.com/tewecske/pollvotr/internal/service"
)

// pollFormOptionFields is how many option inputs the create form shows.
const pollFormOptionFields = 10

// pollFormSlotFields is how many slot rows the date poll form shows.
const pollFormSlotFields = 10

// PollFormView is the create poll form state.
type PollFormView struct {
	Action     string
	Options    []PollFormOption
	Multiple   bool
	MaxChoices string
	// Version and BackURL are set on the settings, edit, and delete forms.
	Version string
	BackURL string
	// PollTitle names the poll on the delete confirmation.
	PollTitle string
	// ConfirmRemoval asks the edit form for the creator's confirmation of the
	// removals in ConfirmMessage.
	ConfirmRemoval bool
	ConfirmMessage string

	// Date poll form: Kind is "date" for it, and "choice" otherwise.
	Kind       string
	IsDate     bool
	ChoiceURL  string
	DateURL    string
	TimeZone   string
	DetectZone bool
	Slots      []PollFormSlot
}

// PollFormSlot is one slot row of the date poll form.
type PollFormSlot struct {
	ID     int64
	Number int
	Date   string
	Start  string
	End    string
}

// PollFormOption is one option input.
type PollFormOption struct {
	ID     int64
	Number int
	Value  string
}

// MyPollsView is the My polls page state.
type MyPollsView struct {
	NewURL  string
	Created PollTableView
	Voted   PollTableView
}

// PollTableView is one My polls table with the labels its template needs.
type PollTableView struct {
	Rows   []PollRowView
	Labels map[string]string
}

// PollRowView is one row of a My polls list.
type PollRowView struct {
	Title  string
	URL    string
	Votes  int
	Closed bool
}

type pollHandler struct {
	auth         *authHandler
	renderer     *PageRenderer
	dependencies Dependencies
}

func newPollHandler(renderer *PageRenderer, auth *authHandler, dependencies Dependencies) *pollHandler {
	return &pollHandler{auth: auth, renderer: renderer, dependencies: dependencies}
}

// registerPollRoutes registers poll creation, My polls, the shared poll page,
// and voting.
func registerPollRoutes(mux *http.ServeMux, polls *pollHandler) {
	for _, prefix := range localizedPrefixes() {
		mux.HandleFunc("GET "+prefix+"/polls", polls.list)
		mux.HandleFunc("GET "+prefix+"/polls/new", polls.newForm)
		mux.HandleFunc("POST "+prefix+"/polls", polls.create)
		mux.HandleFunc("GET "+prefix+"/p/{slug}", polls.show)
		mux.HandleFunc("POST "+prefix+"/p/{slug}/vote", polls.vote)
	}
}

// requireAccount returns the signed-in or guest account, or sends a visitor
// without one to the home page, where "Create a poll" starts a guest.
func (h *pollHandler) requireAccount(writer http.ResponseWriter, request *http.Request) (service.User, locale.Code, bool) {
	language := recoveryLanguage(request)
	user, ok := h.auth.currentUser(request)
	if !ok {
		redirectLocalized(writer, request, language, "/")
		return service.User{}, language, false
	}
	return user, language, true
}

func (h *pollHandler) list(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.requireAccount(writer, request)
	if !ok {
		return
	}
	if h.dependencies.Polls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	mine, err := h.dependencies.Polls.Mine(request.Context(), user.ID)
	if err != nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	page := h.page(request, language, user, "poll-list", "polls.list.title", "polls.list.heading")
	page.MyPolls = &MyPollsView{
		NewURL:  mustLocalePath(language, "/polls/new"),
		Created: PollTableView{Rows: h.rows(language, mine.Created), Labels: page.Labels},
		Voted:   PollTableView{Rows: h.rows(language, mine.Voted), Labels: page.Labels},
	}
	h.render(writer, request, page, http.StatusOK)
}

func (h *pollHandler) rows(language locale.Code, summaries []service.PollSummary) []PollRowView {
	rows := make([]PollRowView, 0, len(summaries))
	for _, summary := range summaries {
		rows = append(rows, PollRowView{
			Title:  summary.Poll.Title,
			URL:    mustLocalePath(language, "/p/"+summary.Poll.Slug),
			Votes:  summary.VoteCount,
			Closed: summary.Closed,
		})
	}
	return rows
}

func (h *pollHandler) newForm(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.requireAccount(writer, request)
	if !ok {
		return
	}
	h.renderForm(writer, request, language, user, FormData{}, nil, http.StatusOK, nil, false, "")
}

func (h *pollHandler) create(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.requireAccount(writer, request)
	if !ok {
		return
	}
	if h.dependencies.Polls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	_ = request.ParseForm()
	options := request.PostForm["option"]
	multiple := request.PostFormValue("mode") == "multiple"
	slots := slotInputs(request)
	maxText := strings.TrimSpace(request.PostFormValue("max_choices"))
	settings, settingValues, deadlineOK := parsePollSettings(request)
	input := service.PollInput{
		Settings:    settings,
		Title:       request.PostFormValue("title"),
		Description: request.PostFormValue("description"),
		Options:     options,
		MultiSelect: multiple,
	}
	if request.PostFormValue("kind") == service.PollKindDate {
		input.Kind = service.PollKindDate
		input.TimeZone = request.PostFormValue("time_zone")
		input.Slots = slots
		input.Options, input.MultiSelect = nil, false
	}
	form := FormData{Submitted: true, Values: map[string]string{
		"title":       input.Title,
		"description": input.Description,
	}}
	maps.Copy(form.Values, settingValues)
	if maxText != "" {
		maxChoices, err := strconv.Atoi(maxText)
		if err != nil {
			maxChoices = -1
		}
		input.MaxChoices = maxChoices
	}
	var poll service.Poll
	var err error
	if deadlineOK {
		poll, err = h.dependencies.Polls.Create(request.Context(), user.ID, input)
	} else {
		err = service.ErrInvalidPollDeadline
	}
	if err != nil {
		message := "polls.error.generic"
		field := ""
		status := http.StatusUnprocessableEntity
		switch {
		case errors.Is(err, service.ErrInvalidPollTitle):
			message, field = "polls.error.title", "poll-title"
		case errors.Is(err, service.ErrInvalidPollDescription):
			message, field = "polls.error.description", "poll-description"
		case errors.Is(err, service.ErrInvalidPollOptions):
			message, field = "polls.error.options", "poll-option-1"
		case errors.Is(err, service.ErrInvalidPollSlots):
			message, field = "polls.error.slots", "poll-slot-date-1"
		case errors.Is(err, service.ErrInvalidPollTimeZone):
			message, field = "polls.error.time_zone", "poll-time-zone"
		case errors.Is(err, service.ErrInvalidPollMaxChoices):
			message, field = "polls.error.max_choices", "poll-max-choices"
		case errors.Is(err, service.ErrInvalidPollSettings):
			message, field = "polls.error.settings", "poll-results"
		case errors.Is(err, service.ErrInvalidPollDeadline):
			message, field = "polls.error.deadline", "poll-deadline"
		case errors.Is(err, service.ErrRateLimited):
			message, status = "polls.error.rate_limited", http.StatusTooManyRequests
			var limited service.RateLimitError
			if errors.As(err, &limited) {
				writer.Header().Set("Retry-After", strconv.Itoa(int(limited.RetryAfter.Seconds())+1))
			}
		default:
			status = http.StatusInternalServerError
		}
		var alerts []Alert
		if field != "" {
			form.Errors = []FieldError{{Field: field, Message: h.auth.translate(language, message)}}
		}
		if status == http.StatusTooManyRequests {
			alerts = []Alert{{Level: "error", Message: h.auth.translate(language, message)}}
		}
		h.renderForm(writer, request, language, user, form, options, status, alerts, multiple, maxText)
		return
	}
	redirectLocalized(writer, request, language, "/p/"+poll.Slug)
}

func (h *pollHandler) renderForm(writer http.ResponseWriter, request *http.Request, language locale.Code, user service.User, form FormData, options []string, status int, alerts []Alert, multiple bool, maxText string) {
	page := h.page(request, language, user, "poll-new", "polls.new.title", "polls.new.heading")
	page.Form = form
	page.Alerts = alerts
	count := max(pollFormOptionFields, len(options))
	count = min(count, service.MaxPollOptions)
	view := &PollFormView{Action: mustLocalePath(language, "/polls"), Multiple: multiple, MaxChoices: maxText}
	for i := range count {
		option := PollFormOption{Number: i + 1}
		if i < len(options) {
			option.Value = options[i]
		}
		view.Options = append(view.Options, option)
	}
	if request.FormValue("kind") == service.PollKindDate {
		view.Kind, view.IsDate = service.PollKindDate, true
		view.TimeZone = strings.TrimSpace(request.PostFormValue("time_zone"))
		view.DetectZone = !form.Submitted
		if view.DetectZone {
			view.TimeZone = "UTC"
		}
		rows := slotInputs(request)
		for i := range min(max(pollFormSlotFields, len(rows)), service.MaxPollSlots) {
			slot := PollFormSlot{Number: i + 1}
			if i < len(rows) {
				slot.Date, slot.Start, slot.End = rows[i].Date, rows[i].Start, rows[i].End
			}
			view.Slots = append(view.Slots, slot)
		}
	}
	view.ChoiceURL = mustLocalePath(language, "/polls/new")
	view.DateURL = mustLocalePath(language, "/polls/new") + "?kind=date"
	page.PollForm = view
	h.render(writer, request, page, status)
}

// page builds the shared page data for an account page.
func (h *pollHandler) page(request *http.Request, language locale.Code, user service.User, kind, titleID, headingID string) PageData {
	page := PageData{
		Language:         string(language),
		Title:            h.auth.translate(language, titleID),
		Heading:          h.auth.translate(language, headingID),
		Kind:             kind,
		CSRFToken:        csrfToken(request),
		Template:         "poll",
		FragmentTemplate: "poll-fragment",
		Labels:           h.labels(language),
		SignInURL:        mustLocalePath(language, "/sign-in"),
	}
	if user.ID > 0 {
		page.Account = settingsAccountMenu(language, user)
		page.GuestBanner = false
	}
	page.Navigation = primaryNavigation(h.renderer, language, user.ID > 0)
	return page
}

func (h *pollHandler) render(writer http.ResponseWriter, request *http.Request, page PageData, status int) {
	if err := h.renderer.RenderRequestStatus(writer, request, page, status); err != nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
	}
}

// labels returns the poll and vote messages keyed by ID with dots replaced by
// underscores.
func (h *pollHandler) labels(language locale.Code) map[string]string {
	labels := map[string]string{}
	for _, id := range h.renderer.catalogs.Keys(language) {
		if strings.HasPrefix(id, "polls.") || strings.HasPrefix(id, "votes.") {
			labels[strings.ReplaceAll(id, ".", "_")] = h.auth.translate(language, id)
		}
	}
	return labels
}

// slotInputs reads the date poll form's slot rows; each row submits a date,
// a start, and an end input, so the three lists line up.
func slotInputs(request *http.Request) []service.SlotInput {
	dates, starts, ends := request.PostForm["slot_date"], request.PostForm["slot_start"], request.PostForm["slot_end"]
	slots := make([]service.SlotInput, 0, len(dates))
	for i, date := range dates {
		slot := service.SlotInput{Date: date}
		if i < len(starts) {
			slot.Start = starts[i]
		}
		if i < len(ends) {
			slot.End = ends[i]
		}
		slots = append(slots, slot)
	}
	return slots
}
