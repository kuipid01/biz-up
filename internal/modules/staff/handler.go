package staff

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	authservice "github.com/kuipid01/bizup/internal/modules/auth/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type SessionIssuer interface {
	Login(context.Context, string, string) (*models.User, authservice.Tokens, error)
}

type Handler struct {
	service  *Service
	sessions SessionIssuer
}

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// RegisterRoutes mounts workspace-scoped team and job endpoints. Permission
// enforcement happens in the workspace route group; the service also checks
// the actor's live role for every mutation.
func RegisterRoutes(router fiber.Router, handler *Handler) {
	router.Get("/jobs", handler.ListJobs)
	router.Post("/jobs", handler.CreateJob)
	router.Patch("/jobs/:jobID", handler.UpdateJob)
	router.Delete("/jobs/:jobID", handler.CancelJob)

	router.Get("/staff", handler.ListTeam)
	router.Post("/staff/invitations", handler.Invite)
	router.Post("/staff/invitations/:invitationID/resend", handler.ResendInvitation)
	router.Delete("/staff/invitations/:invitationID", handler.RevokeInvitation)
	router.Patch("/staff/:memberID", handler.UpdateMember)
	router.Delete("/staff/:memberID", handler.RemoveMember)
}

// RegisterAccountRoutes mounts invitation preview/acceptance and the
// account-level /me context used by the workspace layout. The preview is
// public because the unguessable token is the credential; acceptance is
// optional-auth so a new invitee can claim the stub account in one step.
func RegisterAccountRoutes(
	api fiber.Router,
	handler *Handler,
	authenticate fiber.Handler,
	optionalAuthenticate fiber.Handler,
	sessions SessionIssuer,
) {
	handler.sessions = sessions

	api.Get("/invitations/preview", handler.PreviewInvitation)
	api.Post("/invitations/accept", optionalAuthenticate, handler.AcceptInvitation)
	// Compatibility aliases from the first staff release.
	api.Get("/staff/invitations/preview", handler.PreviewInvitation)
	api.Post("/staff/invitations/accept", optionalAuthenticate, handler.AcceptInvitation)

	account := api.Group("/me", authenticate)
	account.Get("/context", handler.Context)
	account.Get("/invitations", handler.ListInvitations)
	account.Post("/invitations/:invitationID/accept", handler.AcceptInvitationByID)
	account.Post("/invitations/:invitationID/decline", handler.DeclineInvitation)
}

func (h *Handler) listTeam(c fiber.Ctx) (*TeamOverview, error) {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return nil, err
	}
	return h.service.ListTeam(c.Context(), businessID, c.Query("search"))
}

func (h *Handler) ListTeam(c fiber.Ctx) error {
	team, err := h.listTeam(c)
	if err != nil {
		return err
	}
	return c.JSON(team)
}

type inviteRequest struct {
	Email       string   `json:"email"`
	FirstName   string   `json:"first_name"`
	LastName    string   `json:"last_name"`
	Role        string   `json:"role"`
	Permissions []string `json:"permissions"`
	JobTitle    string   `json:"job_title"`
	Department  string   `json:"department"`
}

func (h *Handler) Invite(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	var request inviteRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	invitation, err := h.service.Invite(c.Context(), userID, businessID, CreateInvitationInput{
		Email: request.Email, FirstName: request.FirstName, LastName: request.LastName,
		Role: request.Role, Permissions: request.Permissions,
		JobTitle: request.JobTitle, Department: request.Department,
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(invitation)
}

func (h *Handler) ResendInvitation(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	invitationID, err := uuid.Parse(c.Params("invitationID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	invitation, err := h.service.ResendInvitation(c.Context(), userID, businessID, invitationID)
	if err != nil {
		return err
	}
	return c.JSON(invitation)
}

func (h *Handler) RevokeInvitation(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	invitationID, err := uuid.Parse(c.Params("invitationID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	if err := h.service.RevokeInvitation(c.Context(), userID, businessID, invitationID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) PreviewInvitation(c fiber.Ctx) error {
	preview, err := h.service.PreviewInvitation(c.Context(), c.Query("token"))
	if err != nil {
		return err
	}
	return c.JSON(preview)
}

type acceptInvitationRequest struct {
	Token     string `json:"token"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Password  string `json:"password"`
}

func (h *Handler) AcceptInvitation(c fiber.Ctx) error {
	var request acceptInvitationRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if userID, ok := c.Locals("user_id").(uuid.UUID); ok {
		business, err := h.service.AcceptInvitation(c.Context(), userID, request.Token)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"business_id": business.ID, "business_name": business.Name})
	}
	if strings.TrimSpace(request.Password) == "" {
		return apperrors.WithCode(
			apperrors.UnauthenticatedWithPublicMessage(
				fmt.Errorf("sign in first"), "Sign in to accept this invitation.",
			),
			"sign_in_required", "Sign in to accept this invitation.",
		)
	}
	user, business, err := h.service.ClaimAndAccept(c.Context(), request.Token, ClaimInput{
		FirstName: request.FirstName, LastName: request.LastName, Password: request.Password,
	})
	if err != nil {
		return err
	}
	if h.sessions == nil {
		return fmt.Errorf("session issuer is not configured")
	}
	user, tokens, err := h.sessions.Login(c.Context(), user.Email, request.Password)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{
		"token_type":         "Bearer",
		"access_token":       tokens.AccessToken,
		"refresh_token":      tokens.RefreshToken,
		"access_expires_in":  tokens.AccessExpiresIn,
		"refresh_expires_in": tokens.RefreshExpiresIn,
		"user": fiber.Map{
			"id": user.ID.String(), "first_name": user.FirstName, "last_name": user.LastName,
			"email": user.Email, "email_verified_at": user.EmailVerifiedAt,
		},
		"business_id":   business.ID,
		"business_name": business.Name,
	})
}

func (h *Handler) Context(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	context, err := h.service.Context(c.Context(), userID)
	if err != nil {
		return err
	}
	return c.JSON(context)
}

func (h *Handler) ListInvitations(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	invitations, err := h.service.PendingInvitations(c.Context(), userID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"invitations": invitations})
}

func (h *Handler) AcceptInvitationByID(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	invitationID, err := uuid.Parse(c.Params("invitationID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	business, err := h.service.AcceptInvitationByID(c.Context(), userID, invitationID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"business_id": business.ID, "business_name": business.Name})
}

func (h *Handler) DeclineInvitation(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	invitationID, err := uuid.Parse(c.Params("invitationID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	if err := h.service.DeclineInvitation(c.Context(), userID, invitationID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

type updateMemberRequest struct {
	Role        *string   `json:"role"`
	Permissions *[]string `json:"permissions"`
	JobTitle    *string   `json:"job_title"`
	Department  *string   `json:"department"`
	Status      *string   `json:"status"`
}

func (h *Handler) UpdateMember(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	memberID, err := uuid.Parse(c.Params("memberID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	var request updateMemberRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	member, err := h.service.UpdateMember(c.Context(), userID, businessID, memberID, UpdateMemberInput{
		Role: request.Role, Permissions: request.Permissions,
		JobTitle: request.JobTitle, Department: request.Department, Status: request.Status,
	})
	if err != nil {
		return err
	}
	return c.JSON(member)
}

func (h *Handler) RemoveMember(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	memberID, err := uuid.Parse(c.Params("memberID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	if err := h.service.RemoveMember(c.Context(), userID, businessID, memberID); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (h *Handler) ListJobs(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	filter := JobFilter{
		Status: strings.TrimSpace(c.Query("status")), Search: strings.TrimSpace(c.Query("search")),
	}
	if assignee := strings.TrimSpace(c.Query("assignee_id")); assignee != "" && assignee != "all" {
		id, parseErr := uuid.Parse(assignee)
		if parseErr == nil {
			filter.AssigneeID = &id
		}
	}
	filter.Limit = queryInt(c, "limit", 20)
	filter.Offset = queryInt(c, "offset", 0)
	jobs, total, err := h.service.ListJobs(c.Context(), businessID, filter)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"jobs": jobs, "total": total, "limit": filter.Limit, "offset": filter.Offset})
}

type createJobRequest struct {
	Title       string  `json:"title"`
	Description string  `json:"description"`
	JobType     string  `json:"job_type"`
	Priority    string  `json:"priority"`
	AssigneeID  *string `json:"assignee_id"`
	RelatedType string  `json:"related_type"`
	RelatedID   *string `json:"related_id"`
	DueAt       *string `json:"due_at"`
}

func (h *Handler) CreateJob(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	var request createJobRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	assignee, err := optionalUUID(request.AssigneeID)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid assignee"))
	}
	related, err := optionalUUID(request.RelatedID)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid related_id"))
	}
	due, err := optionalTime(request.DueAt)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("due_at must be an ISO date or timestamp"))
	}
	job, err := h.service.CreateJob(c.Context(), userID, businessID, CreateJobInput{
		Title: request.Title, Description: request.Description, JobType: request.JobType,
		Priority: request.Priority, AssigneeID: assignee,
		RelatedType: request.RelatedType, RelatedID: related, DueAt: due,
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(job)
}

type updateJobRequest struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	Priority    *string `json:"priority"`
	Status      *string `json:"status"`
	AssigneeID  *string `json:"assignee_id"`
	DueAt       *string `json:"due_at"`
}

func (h *Handler) UpdateJob(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	jobID, err := uuid.Parse(c.Params("jobID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	var request updateJobRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	assignee, err := optionalUUID(request.AssigneeID)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid assignee"))
	}
	due, err := optionalTime(request.DueAt)
	if err != nil {
		return apperrors.Invalid(fmt.Errorf("due_at must be an ISO date or timestamp"))
	}
	job, err := h.service.UpdateJob(c.Context(), businessID, jobID, UpdateJobInput{
		Title: request.Title, Description: request.Description, Priority: request.Priority,
		Status: request.Status, AssigneeID: assignee, DueAt: due,
	})
	if err != nil {
		return err
	}
	return c.JSON(job)
}

func (h *Handler) CancelJob(c fiber.Ctx) error {
	businessID, err := businessIDFrom(c)
	if err != nil {
		return err
	}
	jobID, err := uuid.Parse(c.Params("jobID"))
	if err != nil {
		return apperrors.NotFound(err)
	}
	job, err := h.service.CancelJob(c.Context(), businessID, jobID)
	if err != nil {
		return err
	}
	return c.JSON(job)
}

func businessIDFrom(c fiber.Ctx) (uuid.UUID, error) {
	if id, ok := c.Locals("business_id").(uuid.UUID); ok {
		return id, nil
	}
	id, err := uuid.Parse(c.Params("businessID"))
	if err != nil {
		return uuid.Nil, apperrors.NotFound(err)
	}
	return id, nil
}

func queryInt(c fiber.Ctx, key string, fallback int) int {
	value := strings.TrimSpace(c.Query(key))
	if value == "" {
		return fallback
	}
	var parsed int
	if _, err := fmt.Sscanf(value, "%d", &parsed); err != nil || parsed < 0 {
		return fallback
	}
	return parsed
}

func optionalUUID(value *string) (*uuid.UUID, error) {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil, nil
	}
	id, err := uuid.Parse(strings.TrimSpace(*value))
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func optionalTime(value *string) (*time.Time, error) {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil, nil
	}
	raw := strings.TrimSpace(*value)
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return &parsed, nil
		}
	}
	return nil, fmt.Errorf("invalid time")
}
