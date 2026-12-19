package httpadapter

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/tewecske/pollvotr/internal/locale"
	"github.com/tewecske/pollvotr/internal/service"
)

// AdminPollsView is the administrator poll list page state.
type AdminPollsView struct {
	BaseURL     string
	Rows        []AdminPollRowView
	Total       int
	Page        int
	Pages       int
	HasPrevious bool
	HasNext     bool
	PreviousURL string
	NextURL     string
}

// AdminPollRowView is one poll of the administrator list.
type AdminPollRowView struct {
	Title        string
	Slug         string
	URL          string
	Creator      string
	CreatorGuest bool
	CreatedAt    string
	Votes        int
	DeleteURL    string
}

// registerAdminPollRoutes registers the administrator poll list and deletion;
// both pass the shared admin authorization guard.
func registerAdminPollRoutes(mux *http.ServeMux, admin *adminHandler) {
	for _, prefix := range localizedPrefixes() {
		mux.HandleFunc("GET "+prefix+"/admin/polls", admin.polls)
		mux.HandleFunc("POST "+prefix+"/admin/polls/{slug}/delete", admin.deletePoll)
	}
}

func (h *adminHandler) polls(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.authorize(writer, request)
	if !ok {
		return
	}
	h.renderPolls(writer, request, language, user, nil, http.StatusOK)
}

// deletePoll removes any poll with its votes as an audited administrator
// action.
func (h *adminHandler) deletePoll(writer http.ResponseWriter, request *http.Request) {
	user, language, ok := h.authorize(writer, request)
	if !ok {
		return
	}
	if h.dependencies.AdminPolls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	err := h.dependencies.AdminPolls.Delete(request.Context(), adminActionContext(user, request), request.PathValue("slug"))
	switch {
	case err == nil:
		h.renderPolls(writer, request, language, user, []Alert{{Level: "success", Message: h.t(language, "admin.polls.deleted")}}, http.StatusOK)
	case errors.Is(err, service.ErrPollNotFound):
		h.renderState(writer, request, language, PageStateNotFound)
	default:
		renderSimpleError(writer, request, http.StatusInternalServerError)
	}
}

func (h *adminHandler) renderPolls(writer http.ResponseWriter, request *http.Request, language locale.Code, user service.User, alerts []Alert, status int) {
	if h.dependencies.AdminPolls == nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	pageNumber, _ := strconv.Atoi(request.URL.Query().Get("page"))
	list, err := h.dependencies.AdminPolls.List(request.Context(), pageNumber, 0)
	if err != nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
		return
	}
	base := localizedPath(language, "/admin/polls")
	view := &AdminPollsView{
		BaseURL: base, Total: list.Total, Page: list.Page, Pages: list.Pages,
		HasPrevious: list.Page > 1, HasNext: list.Page < list.Pages,
		PreviousURL: base + "?page=" + strconv.Itoa(list.Page-1),
		NextURL:     base + "?page=" + strconv.Itoa(list.Page+1),
	}
	for _, row := range list.Polls {
		creator := row.CreatorEmail
		if creator == "" {
			creator = row.CreatorName
		}
		if creator == "" {
			creator = "#" + strconv.FormatInt(row.Poll.CreatorID, 10)
		}
		view.Rows = append(view.Rows, AdminPollRowView{
			Title:        row.Poll.Title,
			Slug:         row.Poll.Slug,
			URL:          localizedPath(language, "/p/"+row.Poll.Slug),
			Creator:      creator,
			CreatorGuest: row.CreatorGuest,
			CreatedAt:    formatAdminTime(row.Poll.CreatedAt),
			Votes:        row.VoteCount,
			DeleteURL:    localizedPath(language, "/admin/polls/"+row.Poll.Slug+"/delete"),
		})
	}
	pageData := PageData{
		Language:         string(language),
		Title:            h.t(language, "admin.polls.title"),
		Heading:          h.t(language, "admin.polls.heading"),
		Description:      h.t(language, "admin.polls.description"),
		Kind:             "admin",
		CSRFToken:        csrfToken(request),
		Template:         "admin",
		FragmentTemplate: "admin-fragment",
		Alerts:           alerts,
		Labels:           h.labels(language),
		Account:          settingsAccountMenu(language, user),
		Navigation:       primaryNavigation(h.renderer, language, true),
		Admin: &AdminView{
			IsAdmin:  true,
			Page:     "polls",
			Sections: h.adminSections(language, "polls"),
			Polls:    view,
		},
	}
	if err := h.settings.Render(writer, request, pageData, status); err != nil {
		renderSimpleError(writer, request, http.StatusInternalServerError)
	}
}
