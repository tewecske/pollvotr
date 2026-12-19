package httpadapter

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/tewecske/pollvotr/internal/locale"
	"github.com/tewecske/pollvotr/internal/service"
)

// pollEditSpareRows is how many empty option or slot rows the edit form adds
// below the existing ones.
const pollEditSpareRows = 5

// registerPollManageRoutes registers the creator's edit and delete pages.
func registerPollManageRoutes(mux *http.ServeMux, polls *pollHandler) {
	for _, prefix := range localizedPrefixes() {
		mux.HandleFunc("GET "+prefix+"/p/{slug}/edit", polls.editForm)
		mux.HandleFunc("POST "+prefix+"/p/{slug}/edit", polls.editSave)
		mux.HandleFunc("GET "+prefix+"/p/{slug}/delete", polls.deleteForm)
		mux.HandleFunc("POST "+prefix+"/p/{slug}/delete", polls.deletePoll)
	}
}

// editRow is one submitted or stored option or slot row of the edit form.
type editRow struct {
	ID    int64
	Label string
	Slot  service.SlotInput
}

func (h *pollHandler) editForm(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.requireAccount(writer, request)
	if !ok {
		return
	}
	if h.dependencies.Polls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	poll, options, err := h.dependencies.Polls.Options(request.Context(), user.ID, request.PathValue("slug"))
	if err != nil {
		if !h.creatorFailure(writer, request, language, err) {
			renderSimpleError(writer, request, http.StatusInternalServerError)
		}
		return
	}
	rows := make([]editRow, len(options))
	for i, option := range options {
		rows[i] = editRow{ID: option.ID, Label: option.Label, Slot: service.SlotInput{Date: option.SlotDate, Start: option.StartsAt, End: option.EndsAt}}
	}
	maxText := ""
	if poll.MaxChoices > 0 {
		maxText = strconv.Itoa(poll.MaxChoices)
	}
	form := FormData{Submitted: true, Values: map[string]string{"title": poll.Title, "description": poll.Description}}
	h.renderEdit(writer, request, language, user, poll, form, rows, poll.MultiSelect, maxText, http.StatusOK, nil, "")
}

func (h *pollHandler) editSave(writer http.ResponseWriter, request *http.Request) {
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
	poll, _, err := h.dependencies.Polls.Options(request.Context(), user.ID, slug)
	if err != nil {
		if !h.creatorFailure(writer, request, language, err) {
			renderSimpleError(writer, request, http.StatusInternalServerError)
		}
		return
	}
	rows := submittedEditRows(request, poll.Kind == service.PollKindDate)
	multiple := request.PostFormValue("mode") == "multiple"
	maxText := strings.TrimSpace(request.PostFormValue("max_choices"))
	input := service.PollEdit{
		Title:          request.PostFormValue("title"),
		Description:    request.PostFormValue("description"),
		MultiSelect:    multiple,
		ConfirmRemoval: isChecked(request.PostFormValue("confirm_removal")),
	}
	if maxText != "" {
		if input.MaxChoices, err = strconv.Atoi(maxText); err != nil {
			input.MaxChoices = -1
		}
	}
	for _, row := range rows {
		input.Options = append(input.Options, service.OptionEdit{ID: row.ID, Label: row.Label, Slot: row.Slot})
	}
	version, err := strconv.ParseInt(request.PostFormValue("version"), 10, 64)
	if err != nil {
		version = -1
	}
	form := FormData{Submitted: true, Values: map[string]string{"title": input.Title, "description": input.Description}}
	_, err = h.dependencies.Polls.Edit(request.Context(), user.ID, slug, input, version)
	if err == nil {
		redirectLocalized(writer, request, language, "/p/"+poll.Slug)
		return
	}
	if h.creatorFailure(writer, request, language, err) {
		return
	}
	if errors.Is(err, service.ErrRecordNotFound) {
		// The poll was deleted meanwhile: that is not a conflict.
		_ = h.renderer.RenderState(writer, request, language, PageStateNotFound)
		return
	}
	message, field, status := "polls.error.generic", "", http.StatusInternalServerError
	confirm := ""
	var confirmation service.RemovalConfirmationError
	switch {
	case errors.As(err, &confirmation):
		message, status = "polls.error.removal_confirm", http.StatusUnprocessableEntity
		confirm = h.removalMessage(language, confirmation)
	case errors.Is(err, service.ErrInvalidPollTitle):
		message, field, status = "polls.error.title", "poll-title", http.StatusUnprocessableEntity
	case errors.Is(err, service.ErrInvalidPollDescription):
		message, field, status = "polls.error.description", "poll-description", http.StatusUnprocessableEntity
	case errors.Is(err, service.ErrInvalidPollOptions):
		message, field, status = "polls.error.options", "poll-option-1", http.StatusUnprocessableEntity
	case errors.Is(err, service.ErrInvalidPollSlots):
		message, field, status = "polls.error.slots", "poll-slot-date-1", http.StatusUnprocessableEntity
	case errors.Is(err, service.ErrInvalidPollMaxChoices):
		message, field, status = "polls.error.max_choices", "poll-max-choices", http.StatusUnprocessableEntity
	case errors.Is(err, service.ErrMultiVoteExists):
		message, status = "polls.error.multi_votes", http.StatusUnprocessableEntity
	case service.IsWriteConflict(err):
		message, status = "polls.error.conflict", http.StatusConflict
	}
	if field != "" {
		form.Errors = []FieldError{{Field: field, Message: h.auth.translate(language, message)}}
	}
	alerts := []Alert{{Level: "error", Message: h.auth.translate(language, message)}}
	h.renderEdit(writer, request, language, user, poll, form, rows, multiple, maxText, status, alerts, confirm)
}

// removalMessage lists the removals with votes, for example
// "Pizza (3 votes), Soup (1 vote)".
func (h *pollHandler) removalMessage(language locale.Code, confirmation service.RemovalConfirmationError) string {
	parts := make([]string, 0, len(confirmation.Removed))
	for _, removed := range confirmation.Removed {
		id := "polls.edit.votes_many"
		if removed.Votes == 1 {
			id = "polls.edit.votes_one"
		}
		parts = append(parts, h.auth.translateWith(language, id, map[string]string{"label": removed.Label, "count": strconv.Itoa(removed.Votes)}))
	}
	return h.auth.translateWith(language, "polls.edit.confirm_removal", map[string]string{"list": strings.Join(parts, ", ")})
}

// submittedEditRows reads the edit form's rows: each row submits an ID input
// next to its label (choice) or its date, start, and end (date poll), so the
// lists line up.
func submittedEditRows(request *http.Request, isDate bool) []editRow {
	var ids []string
	if isDate {
		ids = request.PostForm["slot_id"]
	} else {
		ids = request.PostForm["option_id"]
	}
	labels, slots := request.PostForm["option"], slotInputs(request)
	count := len(labels)
	if isDate {
		count = len(slots)
	}
	rows := make([]editRow, 0, count)
	for i := range count {
		row := editRow{}
		if i < len(ids) && ids[i] != "" {
			id, err := strconv.ParseInt(ids[i], 10, 64)
			if err != nil || id <= 0 {
				id = -1
			}
			row.ID = id
		}
		if isDate {
			row.Slot = slots[i]
		} else {
			row.Label = labels[i]
		}
		rows = append(rows, row)
	}
	return rows
}

func (h *pollHandler) renderEdit(writer http.ResponseWriter, request *http.Request, language locale.Code, user service.User, poll service.Poll, form FormData, rows []editRow, multiple bool, maxText string, status int, alerts []Alert, confirm string) {
	page := h.page(request, language, user, "poll-edit", "polls.edit.title", "polls.edit.heading")
	page.Form = form
	page.Alerts = alerts
	view := &PollFormView{
		Action:         mustLocalePath(language, "/p/"+poll.Slug+"/edit"),
		BackURL:        mustLocalePath(language, "/p/"+poll.Slug),
		Version:        strconv.FormatInt(poll.Version, 10),
		Multiple:       multiple,
		MaxChoices:     maxText,
		IsDate:         poll.Kind == service.PollKindDate,
		TimeZone:       poll.TimeZone,
		ConfirmRemoval: confirm != "",
		ConfirmMessage: confirm,
	}
	if request.Method == http.MethodPost && request.PostFormValue("version") != "" {
		view.Version = request.PostFormValue("version")
	}
	total := min(len(rows)+pollEditSpareRows, service.MaxPollOptions)
	for i := range total {
		row := editRow{}
		if i < len(rows) {
			row = rows[i]
		}
		if view.IsDate {
			view.Slots = append(view.Slots, PollFormSlot{ID: max(row.ID, 0), Number: i + 1, Date: row.Slot.Date, Start: row.Slot.Start, End: row.Slot.End})
		} else {
			view.Options = append(view.Options, PollFormOption{ID: max(row.ID, 0), Number: i + 1, Value: row.Label})
		}
	}
	page.PollForm = view
	h.render(writer, request, page, status)
}

func (h *pollHandler) deleteForm(writer http.ResponseWriter, request *http.Request) {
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
	page := h.page(request, language, user, "poll-delete", "polls.delete.title", "polls.delete.heading")
	page.PollForm = &PollFormView{
		Action:    mustLocalePath(language, "/p/"+poll.Slug+"/delete"),
		BackURL:   mustLocalePath(language, "/p/"+poll.Slug),
		PollTitle: poll.Title,
	}
	h.render(writer, request, page, http.StatusOK)
}

func (h *pollHandler) deletePoll(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.requireAccount(writer, request)
	if !ok {
		return
	}
	if h.dependencies.Polls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	if err := h.dependencies.Polls.Delete(request.Context(), user.ID, request.PathValue("slug")); err != nil {
		if !h.creatorFailure(writer, request, language, err) {
			renderSimpleError(writer, request, http.StatusInternalServerError)
		}
		return
	}
	redirectLocalized(writer, request, language, "/polls")
}
