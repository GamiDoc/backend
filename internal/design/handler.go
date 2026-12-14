package design

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gamidoc/backend/internal/docname"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gamidoc/backend/internal/ai"
	appmiddleware "github.com/gamidoc/backend/internal/http/middleware"
	"github.com/gamidoc/backend/internal/http/response"
	"github.com/gamidoc/backend/internal/project"
	"github.com/gamidoc/backend/internal/session"
	"github.com/gamidoc/backend/internal/wizard"
	"github.com/go-chi/chi/v5"
)

type SessionGuard interface {
	FindByID(ctx context.Context, id string) (session.Session, error)
}

type ProjectGuard interface {
	FindByID(ctx context.Context, id string) (project.Project, error)
}

type Handler struct {
	service       *Service
	assistant     ai.Assistant
	reports       *ReportService
	sessions      SessionGuard
	sessionStates StateStore
	projects      ProjectGuard
	projectStates StateStore
	locks         *ownerLocks
	prefill       *prefillRunner
	documents     *reportRunner
	evaluation    *evaluationFiller // nil until WithEvaluationStore
}

func NewHandler(
	service *Service,
	assistant ai.Assistant,
	reports *ReportService,
	sessions SessionGuard,
	sessionStates StateStore,
	projects ProjectGuard,
	projectStates StateStore,
) *Handler {
	locks := newOwnerLocks()
	return &Handler{
		service:       service,
		assistant:     assistant,
		reports:       reports,
		sessions:      sessions,
		sessionStates: sessionStates,
		projects:      projects,
		projectStates: projectStates,
		locks:         locks,
		prefill:       newPrefillRunner(NewPrefiller(assistant), service, locks),
		documents:     newReportRunner(reports, locks),
	}
}

// WithLogger sets the logger of the background AI prefill.
func (h *Handler) WithLogger(logger *slog.Logger) *Handler {
	if logger != nil {
		h.prefill.logger = logger
		h.documents.logger = logger
		if h.reports != nil {
			h.reports.logger = logger
		}
	}
	return h
}

// WithPrefillTimeout sets the maximum duration of a whole AI prefill job.
func (h *Handler) WithPrefillTimeout(timeout time.Duration) *Handler {
	if timeout > 0 {
		h.prefill.timeout = timeout
	}
	return h
}

// WithPrefillMode sets how the AI prefill calls the model: PrefillModeSections (one call per
// section, default) or PrefillModeSingle (one call for everything).
func (h *Handler) WithPrefillMode(mode string) *Handler {
	if mode == PrefillModeSingle || mode == PrefillModeSections {
		h.prefill.mode = mode
	}
	return h
}

// lock serializes the state changes of one design (requests and the AI prefill job).
func (h *Handler) lock(o owner) func() {
	return h.locks.lock(ownerKey(o))
}

type owner struct {
	kind   string
	id     string
	states StateStore
}

func (h *Handler) SessionRoutes() chi.Router {
	r := chi.NewRouter()
	h.mountShared(r, h.forSession)
	return r
}

func (h *Handler) ProjectRoutes() chi.Router {
	r := chi.NewRouter()
	h.mountShared(r, h.forProject)
	r.Get("/reports", h.forProject(h.listReports))
	r.Delete("/reports/{reportId}", h.forProject(h.deleteReport))
	r.Patch("/reports/{reportId}", h.forProject(h.renameReport))
	r.Post("/evaluation/ai-fill", h.forProject(h.fillEvaluation))
	r.Post("/import-session", h.forProject(h.importSession))
	return r
}

func (h *Handler) mountShared(r chi.Router, guard func(func(http.ResponseWriter, *http.Request, owner)) http.HandlerFunc) {
	r.Get("/", guard(h.getState))
	r.Put("/spark", guard(h.saveSpark))
	r.Put("/title", guard(h.saveTitle))
	r.Put("/section/{sectionNumber}", guard(h.saveSection))
	r.Get("/dashboard", guard(h.dashboard))
	r.Post("/generate-pdf", guard(h.generatePDF))
	r.Post("/images", guard(h.uploadImage))
	r.Get("/faq/{sectionNumber}", guard(h.faq))
	r.Post("/ai/rewrite", guard(h.rewrite))
	r.Post("/ai/chat", guard(h.chat))
}

func (h *Handler) forSession(next func(http.ResponseWriter, *http.Request, owner)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sessionID := chi.URLParam(r, "sessionId")
		if sessionID == "" {
			response.WriteError(w, http.StatusBadRequest, "INVALID_SESSION_ID", "Invalid session id", nil)
			return
		}

		if _, err := h.sessions.FindByID(r.Context(), sessionID); err != nil {
			if errors.Is(err, session.ErrSessionNotFound) {
				response.WriteError(w, http.StatusNotFound, "SESSION_NOT_FOUND", "Session not found", nil)
				return
			}
			response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
			return
		}

		next(w, r, owner{kind: "sessions", id: sessionID, states: h.sessionStates})
	}
}

func (h *Handler) forProject(next func(http.ResponseWriter, *http.Request, owner)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID := appmiddleware.GetAuthUserID(r.Context())
		if userID == "" {
			response.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", nil)
			return
		}

		projectID := chi.URLParam(r, "projectId")
		if projectID == "" {
			response.WriteError(w, http.StatusBadRequest, "INVALID_PROJECT_ID", "Invalid project id", nil)
			return
		}

		found, err := h.projects.FindByID(r.Context(), projectID)
		if err != nil {
			if errors.Is(err, project.ErrProjectNotFound) {
				response.WriteError(w, http.StatusNotFound, "PROJECT_NOT_FOUND", "Project not found", nil)
				return
			}
			response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
			return
		}

		if found.UserID != userID {
			response.WriteError(w, http.StatusForbidden, "FORBIDDEN", "Project does not belong to user", nil)
			return
		}

		next(w, r, owner{kind: "projects", id: projectID, states: h.projectStates})
	}
}

func decodeOptional(r *http.Request, target any) error {
	err := json.NewDecoder(r.Body).Decode(target)
	if err != nil && errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (h *Handler) getState(w http.ResponseWriter, r *http.Request, o owner) {
	status, err := o.states.Get(r.Context(), o.id)
	if err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	status.Reports = h.reports.MarkMissing(r.Context(), status.Reports)
	response.WriteJSON(w, http.StatusOK, h.documents.withLiveness(o, h.prefill.withLiveness(o, status)))
}

// saveSpark stores the Spark and, if it is not empty and AI is available, starts the
// background prefill of the empty sections (progress in designStatus.prefill).
func (h *Handler) saveSpark(w http.ResponseWriter, r *http.Request, o owner) {
	var input struct {
		Spark string `json:"spark"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}

	unlock := h.lock(o)
	defer unlock()

	status, err := o.states.Get(r.Context(), o.id)
	if err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	status = h.service.SaveSpark(status, input.Spark)

	var job struct {
		id  string
		ctx context.Context
	}
	if status.Spark != "" && ai.SupportsJSON(h.assistant) && h.service.HasEmptySection(status) {
		prefill, ctx := h.prefill.prepare(r.Context(), o)
		status.Prefill = prefill
		job.id, job.ctx = prefill.JobID, ctx
	}

	if err := o.states.Save(r.Context(), o.id, status); err != nil {
		if job.id != "" {
			h.prefill.release(o, job.id)
		}
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	if job.id != "" {
		go h.prefill.run(job.ctx, o, job.id, status.Spark)
	}

	response.WriteJSON(w, http.StatusOK, map[string]any{
		"designStatus":   status,
		"prefillStarted": job.id != "",
		// Kept for older clients: the prefill is asynchronous, nothing is applied yet.
		"prefillApplied": false,
		"prefillFailed":  false,
	})
}

func (h *Handler) saveSection(w http.ResponseWriter, r *http.Request, o owner) {
	sectionValue := chi.URLParam(r, "sectionNumber")
	sectionNumber, err := strconv.Atoi(sectionValue)
	if err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_SECTION_NUMBER", "Invalid section number", nil)
		return
	}

	var input struct {
		Content  json.RawMessage `json:"content"`
		Complete *bool           `json:"complete"`
		Skip     bool            `json:"skip"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}

	unlock := h.lock(o)
	defer unlock()

	status, err := o.states.Get(r.Context(), o.id)
	if err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	updated, err := h.service.SaveSection(status, sectionNumber, input.Content, input.Complete, input.Skip)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidSectionNumber):
			response.WriteError(w, http.StatusBadRequest, "INVALID_SECTION_NUMBER", "Invalid section number", nil)
		case errors.Is(err, ErrInvalidSectionData):
			response.WriteError(w, http.StatusBadRequest, "INVALID_SECTION_DATA", "Invalid section data", nil)
		case errors.Is(err, ErrSectionLocked):
			response.WriteError(w, http.StatusBadRequest, "SECTION_LOCKED", "Sections must be traversed in order on the first pass", nil)
		default:
			response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		}
		return
	}

	if err := o.states.Save(r.Context(), o.id, updated); err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	response.WriteJSON(w, http.StatusOK, map[string]any{
		"sectionNumber": sectionNumber,
		"section":       updated.Section(sectionNumber),
		"designStatus":  updated,
	})
}

func (h *Handler) dashboard(w http.ResponseWriter, r *http.Request, o owner) {
	status, err := o.states.Get(r.Context(), o.id)
	if err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	dashboard, err := h.service.Dashboard(status)
	if err != nil {
		if errors.Is(err, ErrDashboardLocked) {
			response.WriteError(w, http.StatusForbidden, "DASHBOARD_LOCKED", "Complete a full first pass with at least one filled section first", nil)
			return
		}
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	response.WriteJSON(w, http.StatusOK, dashboard)
}

// generatePDF starts the generation of a final document ({"format": "report" | "gdd"}) in
// the background; the result appears in designStatus.reportJob.
func (h *Handler) generatePDF(w http.ResponseWriter, r *http.Request, o owner) {
	var input struct {
		Format string `json:"format"`
	}
	if err := decodeOptional(r, &input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	if input.Format == "" {
		input.Format = ReportFormatReport
	}
	if !ValidReportFormat(input.Format) {
		response.WriteError(w, http.StatusBadRequest, "INVALID_REPORT_FORMAT", "Format must be \"report\", \"gdd\", \"evaluation\" or \"evaluation-plan\"", nil)
		return
	}

	unlock := h.lock(o)
	defer unlock()

	status, err := o.states.Get(r.Context(), o.id)
	if err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	// The UX evaluation report needs the project's complete evaluation wizard, not the design.
	var evaluation *wizard.Status
	if IsEvaluationFormat(input.Format) {
		if o.kind != "projects" {
			response.WriteError(w, http.StatusBadRequest, "INVALID_REPORT_FORMAT", "The evaluation report is available for projects only", nil)
			return
		}
		found, err := h.projects.FindByID(r.Context(), o.id)
		if err != nil {
			response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
			return
		}
		if wizard.ValidateComplete(found.Wizard) != nil {
			response.WriteError(w, http.StatusConflict, "EVALUATION_INCOMPLETE", "Complete the four evaluation steps first", nil)
			return
		}
		evaluation = &found.Wizard
	} else if _, err := h.service.Dashboard(status); err != nil {
		response.WriteError(w, http.StatusForbidden, "DASHBOARD_LOCKED", "Complete a full first pass with at least one filled section first", nil)
		return
	}

	job, ctx := h.documents.prepare(r.Context(), o, input.Format)
	status.ReportJob = job
	if err := o.states.Save(r.Context(), o.id, status); err != nil {
		h.documents.release(o, job.JobID)
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}
	// The document is named after the title set in the overview, else the project name.
	jobStatus := status
	jobStatus.Title = DesignTitle(status, h.projectName(r.Context(), o))
	jobStatus.Evaluation = evaluation
	go h.documents.run(ctx, o, *job, jobStatus)

	response.WriteJSON(w, http.StatusAccepted, map[string]any{
		"designStatus": status,
		"reportJob":    job,
	})
}

// renameReport changes the file name of a generated document ({"name": "..."}).
func (h *Handler) renameReport(w http.ResponseWriter, r *http.Request, o owner) {
	var input struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	reportID := chi.URLParam(r, "reportId")
	unlock := h.lock(o)
	defer unlock()

	renamed, err := h.reports.Rename(r.Context(), o.id, reportID, input.Name)
	switch {
	case errors.Is(err, docname.ErrInvalidName):
		response.WriteError(w, http.StatusBadRequest, "INVALID_NAME", "Use letters or digits in the name", nil)
		return
	case errors.Is(err, ErrReportNotFound):
		response.WriteError(w, http.StatusNotFound, "REPORT_NOT_FOUND", "Report not found", nil)
		return
	case errors.Is(err, ErrReportFileMissing):
		response.WriteError(w, http.StatusConflict, "PDF_NOT_FOUND", "The PDF file is no longer available", nil)
		return
	case err != nil:
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	// The last generation may point to this document: follow the new file.
	if status, err := o.states.Get(r.Context(), o.id); err == nil && status.ReportJob != nil &&
		status.ReportJob.Report != nil && status.ReportJob.Report.ID == reportID {
		status.ReportJob.Report.URL = renamed.URL
		_ = o.states.Save(r.Context(), o.id, status)
	}
	response.WriteJSON(w, http.StatusOK, renamed)
}

// deleteReport removes a generated document of the project (record and PDF file).
func (h *Handler) deleteReport(w http.ResponseWriter, r *http.Request, o owner) {
	reportID := chi.URLParam(r, "reportId")
	unlock := h.lock(o)
	defer unlock()

	if err := h.reports.Delete(r.Context(), o.id, reportID); err != nil {
		if errors.Is(err, ErrReportNotFound) {
			response.WriteError(w, http.StatusNotFound, "REPORT_NOT_FOUND", "Report not found", nil)
			return
		}
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	// The last generation may point to the deleted document: forget its link.
	if status, err := o.states.Get(r.Context(), o.id); err == nil && status.ReportJob != nil &&
		status.ReportJob.Report != nil && status.ReportJob.Report.ID == reportID {
		status.ReportJob.Report = nil
		_ = o.states.Save(r.Context(), o.id, status)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listReports(w http.ResponseWriter, r *http.Request, o owner) {
	reports, err := h.reports.List(r.Context(), o.id)
	if err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}
	reports = h.reports.WithFileNames(h.reports.MarkMissing(r.Context(), reports))

	response.WriteJSON(w, http.StatusOK, map[string]any{
		"reports": reports,
		"total":   len(reports),
	})
}

func (h *Handler) importSession(w http.ResponseWriter, r *http.Request, o owner) {
	var input struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.SessionID == "" {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}

	incoming, err := h.sessionStates.Get(r.Context(), input.SessionID)
	if err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	if !incoming.HasContent() && incoming.Spark == "" {
		if _, err := h.sessions.FindByID(r.Context(), input.SessionID); err != nil {
			if errors.Is(err, session.ErrSessionNotFound) {
				response.WriteError(w, http.StatusNotFound, "SESSION_NOT_FOUND", "Session not found", nil)
				return
			}
			response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
			return
		}
		response.WriteError(w, http.StatusConflict, "SESSION_DESIGN_EMPTY", "Session has no design content to import", nil)
		return
	}

	unlock := h.lock(o)
	defer unlock()

	existing, err := o.states.Get(r.Context(), o.id)
	if err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	if existing.HasContent() {
		response.WriteError(w, http.StatusConflict, "DESIGN_NOT_EMPTY", "Project already has design content", nil)
		return
	}

	if len(incoming.Reports) > 0 {
		if err := h.reports.Persist(r.Context(), o.id, incoming.Reports); err != nil {
			response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
			return
		}
		incoming.Reports = nil
	}

	if err := o.states.Save(r.Context(), o.id, incoming); err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	response.WriteJSON(w, http.StatusOK, incoming)
}

func (h *Handler) faq(w http.ResponseWriter, r *http.Request, o owner) {
	sectionValue := chi.URLParam(r, "sectionNumber")
	sectionNumber, err := strconv.Atoi(sectionValue)
	if err != nil || sectionNumber < 1 || sectionNumber > SectionCount {
		response.WriteError(w, http.StatusBadRequest, "INVALID_SECTION_NUMBER", "Invalid section number", nil)
		return
	}

	response.WriteJSON(w, http.StatusOK, map[string]any{
		"sectionNumber": sectionNumber,
		"faq":           SectionFAQ(sectionNumber),
	})
}

func (h *Handler) rewrite(w http.ResponseWriter, r *http.Request, o owner) {
	var input struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}

	rewritten, err := h.assistant.Rewrite(r.Context(), input.Text)
	if err != nil {
		if errors.Is(err, ai.ErrEmptyText) {
			response.WriteError(w, http.StatusBadRequest, "EMPTY_TEXT", "Text is required", nil)
			return
		}
		writeAIError(w, err)
		return
	}

	response.WriteJSON(w, http.StatusOK, map[string]any{
		"text":         rewritten,
		"previousText": input.Text,
	})
}

func (h *Handler) chat(w http.ResponseWriter, r *http.Request, o owner) {
	var input struct {
		SectionNumber int    `json:"sectionNumber"`
		Message       string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	if input.SectionNumber < 1 || input.SectionNumber > SectionCount {
		response.WriteError(w, http.StatusBadRequest, "INVALID_SECTION_NUMBER", "Invalid section number", nil)
		return
	}

	reply, err := h.assistant.Chat(r.Context(), ai.Section{
		Number: input.SectionNumber,
		Name:   SectionName(input.SectionNumber),
	}, input.Message)
	if err != nil {
		writeAIError(w, err)
		return
	}

	response.WriteJSON(w, http.StatusOK, map[string]any{
		"sectionNumber": input.SectionNumber,
		"reply":         reply,
		"faq":           SectionFAQ(input.SectionNumber),
	})
}

// writeAIError answers a failed AI call; a problem with the user's own key is named.
func writeAIError(w http.ResponseWriter, err error) {
	if message := ai.OwnKeyMessage(err); message != "" {
		response.WriteError(w, http.StatusBadGateway, "AI_OWN_KEY_ERROR", message, nil)
		return
	}
	response.WriteError(w, http.StatusBadGateway, "AI_PROVIDER_ERROR", "AI provider error", nil)
}
