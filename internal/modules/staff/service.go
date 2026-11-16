package staff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const (
	invitationTTL = 7 * 24 * time.Hour

	PermissionDashboard   = "dashboard"
	PermissionOrders      = "orders"
	PermissionCustomers   = "customers"
	PermissionProducts    = "products"
	PermissionInbox       = "inbox"
	PermissionAutomations = "automations"
	PermissionBilling     = "billing"
	PermissionStaff       = "staff"
	PermissionJobs        = "jobs"
	PermissionReports     = "reports"
	PermissionSettings    = "settings"
)

var allPermissions = []string{
	PermissionDashboard, PermissionOrders, PermissionCustomers, PermissionProducts,
	PermissionInbox, PermissionAutomations, PermissionBilling, PermissionStaff,
	PermissionJobs, PermissionReports, PermissionSettings,
}

var rolePermissions = map[string][]string{
	string(models.BusinessRoleOwner):     allPermissions,
	string(models.BusinessRoleAdmin):     allPermissions,
	string(models.BusinessRoleManager):   {PermissionDashboard, PermissionOrders, PermissionCustomers, PermissionProducts, PermissionInbox, PermissionAutomations, PermissionJobs, PermissionReports},
	string(models.BusinessRoleSales):     {PermissionDashboard, PermissionOrders, PermissionCustomers, PermissionJobs},
	string(models.BusinessRoleSupport):   {PermissionDashboard, PermissionInbox, PermissionCustomers, PermissionOrders, PermissionJobs},
	string(models.BusinessRoleCatalogue): {PermissionDashboard, PermissionProducts, PermissionJobs},
	string(models.BusinessRoleFinance):   {PermissionDashboard, PermissionBilling, PermissionReports, PermissionJobs},
	string(models.BusinessRoleStaff):     {PermissionDashboard, PermissionOrders, PermissionCustomers, PermissionInbox, PermissionJobs},
}

type SeatPolicy interface {
	StaffAllowance(context.Context, uuid.UUID) (limit int, planName string, subscribed bool, err error)
}

type Config struct {
	FrontendURL string
}

type Service struct {
	repo        *Repository
	seats       SeatPolicy
	mailer      email.Sender
	frontendURL string
}

func New(repo *Repository, seats SeatPolicy, mailer email.Sender, cfg Config) *Service {
	return &Service{
		repo: repo, seats: seats, mailer: mailer,
		frontendURL: strings.TrimRight(strings.TrimSpace(cfg.FrontendURL), "/"),
	}
}

type SeatUsage struct {
	Used       int64  `json:"used"`
	Limit      int    `json:"limit"`
	PlanName   string `json:"plan_name"`
	Subscribed bool   `json:"subscribed"`
}

type TeamOverview struct {
	Members     []MemberView `json:"members"`
	Invitations []Invitation `json:"invitations"`
	Seats       SeatUsage    `json:"seats"`
}

type CreateInvitationInput struct {
	Email       string
	FirstName   string
	LastName    string
	Role        string
	Permissions []string
	JobTitle    string
	Department  string
}

type UpdateMemberInput struct {
	Role        *string
	Permissions *[]string
	JobTitle    *string
	Department  *string
	Status      *string
}

type JobFilter struct {
	Status     string
	AssigneeID *uuid.UUID
	Search     string
	Limit      int
	Offset     int
}

type CreateJobInput struct {
	Title       string
	Description string
	JobType     string
	Priority    string
	AssigneeID  *uuid.UUID
	RelatedType string
	RelatedID   *uuid.UUID
	DueAt       *time.Time
}

type UpdateJobInput struct {
	Title       *string
	Description *string
	Priority    *string
	Status      *string
	AssigneeID  *uuid.UUID
	DueAt       *time.Time
}

func normalizeRole(value string) string {
	role := strings.ToLower(strings.TrimSpace(value))
	if _, ok := rolePermissions[role]; !ok {
		return string(models.BusinessRoleStaff)
	}
	return role
}

func normalizePermissions(role string, values []string) (models.JSONB, error) {
	if len(values) == 0 {
		values = rolePermissions[role]
	}
	allowed := make(map[string]bool, len(allPermissions))
	for _, permission := range allPermissions {
		allowed[permission] = true
	}
	seen := make(map[string]bool, len(values))
	clean := make([]string, 0, len(values))
	for _, permission := range values {
		permission = strings.ToLower(strings.TrimSpace(permission))
		if permission == "" || seen[permission] {
			continue
		}
		if !allowed[permission] {
			return nil, apperrors.Invalid(fmt.Errorf("unknown permission %q", permission))
		}
		seen[permission] = true
		clean = append(clean, permission)
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return nil, err
	}
	return models.JSONB(encoded), nil
}

func (s *Service) SeatUsage(ctx context.Context, businessID uuid.UUID) (SeatUsage, error) {
	workspaceIDs, err := s.repo.OwnedWorkspaceIDs(ctx, businessID)
	if err != nil {
		return SeatUsage{}, err
	}
	staffCount, err := s.repo.CountDistinctStaff(ctx, workspaceIDs)
	if err != nil {
		return SeatUsage{}, err
	}
	pending, err := s.repo.CountPendingInvitations(ctx, workspaceIDs)
	if err != nil {
		return SeatUsage{}, err
	}
	usage := SeatUsage{Used: staffCount + pending}
	if s.seats == nil {
		return usage, nil
	}
	limit, planName, subscribed, err := s.seats.StaffAllowance(ctx, businessID)
	if err != nil {
		return SeatUsage{}, err
	}
	usage.Limit = limit
	usage.PlanName = planName
	usage.Subscribed = subscribed
	return usage, nil
}

func (s *Service) ListTeam(ctx context.Context, businessID uuid.UUID, search string) (*TeamOverview, error) {
	members, err := s.repo.ListMembers(ctx, businessID, search)
	if err != nil {
		return nil, err
	}
	invitations, err := s.repo.ListInvitations(ctx, businessID)
	if err != nil {
		return nil, err
	}
	seats, err := s.SeatUsage(ctx, businessID)
	if err != nil {
		return nil, err
	}
	return &TeamOverview{Members: members, Invitations: invitations, Seats: seats}, nil
}

func (s *Service) Invite(ctx context.Context, actorID, businessID uuid.UUID, in CreateInvitationInput) (*Invitation, error) {
	emailAddress := strings.ToLower(strings.TrimSpace(in.Email))
	if emailAddress == "" || !strings.Contains(emailAddress, "@") {
		return nil, apperrors.Invalid(fmt.Errorf("a valid email address is required"))
	}
	firstName := strings.TrimSpace(in.FirstName)
	lastName := strings.TrimSpace(in.LastName)
	if firstName == "" || lastName == "" {
		return nil, apperrors.Invalid(fmt.Errorf("first and last name are required"))
	}
	role := normalizeRole(in.Role)
	permissions, err := normalizePermissions(role, in.Permissions)
	if err != nil {
		return nil, err
	}
	seats, err := s.SeatUsage(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if !seats.Subscribed {
		return nil, apperrors.Conflict(fmt.Errorf("choose a subscription plan before inviting staff"))
	}
	if seats.Limit > 0 && seats.Used >= int64(seats.Limit) {
		return nil, apperrors.Conflict(fmt.Errorf("your %s plan includes %d staff seat%s; upgrade your plan to invite more", seats.PlanName, seats.Limit, map[bool]string{true: "", false: "s"}[seats.Limit == 1]))
	}

	user, err := s.repo.UserByEmail(ctx, emailAddress)
	if err != nil {
		return nil, err
	}
	if user != nil {
		existing, err := s.repo.ExistingMembership(ctx, businessID, user.ID)
		if err != nil {
			return nil, err
		}
		if existing != nil && existing.Status != models.MembershipStatusRemoved {
			return nil, apperrors.Conflict(fmt.Errorf("this person is already a member or has a pending invitation"))
		}
		if existing == nil {
			if err := s.repo.CreateInvitedMembership(ctx, businessID, user.ID, role, permissions, strings.TrimSpace(in.JobTitle), strings.TrimSpace(in.Department)); err != nil {
				return nil, err
			}
		} else if err := s.repo.ReactivateInvitedMembership(ctx, businessID, user.ID, role, permissions, strings.TrimSpace(in.JobTitle), strings.TrimSpace(in.Department)); err != nil {
			return nil, err
		}
	}

	token, hash, err := newInvitationToken()
	if err != nil {
		return nil, err
	}
	invitation := &Invitation{
		ID: uuid.New(), BusinessID: businessID, Email: emailAddress,
		FirstName: firstName, LastName: lastName, Role: role,
		Permissions: permissions, JobTitle: strings.TrimSpace(in.JobTitle),
		Department: strings.TrimSpace(in.Department), TokenHash: hash,
		Status: InvitationPending, InvitedBy: actorID,
		ExpiresAt: time.Now().UTC().Add(invitationTTL),
	}
	if err := s.repo.CreateInvitation(ctx, invitation); err != nil {
		return nil, err
	}
	if err := s.sendInvitation(ctx, invitation, token); err != nil {
		_ = s.repo.UpdateInvitation(ctx, invitation.ID, map[string]any{"status": InvitationRevoked})
		return nil, err
	}
	return invitation, nil
}

func (s *Service) ResendInvitation(ctx context.Context, businessID, invitationID uuid.UUID) (*Invitation, error) {
	invitation, err := s.repo.InvitationByID(ctx, businessID, invitationID)
	if err != nil {
		return nil, err
	}
	if invitation.Status != InvitationPending {
		return nil, apperrors.Conflict(fmt.Errorf("this invitation is no longer pending"))
	}
	token, hash, err := newInvitationToken()
	if err != nil {
		return nil, err
	}
	expires := time.Now().UTC().Add(invitationTTL)
	if err := s.repo.UpdateInvitation(ctx, invitation.ID, map[string]any{"token_hash": hash, "expires_at": expires}); err != nil {
		return nil, err
	}
	invitation.TokenHash = hash
	invitation.ExpiresAt = expires
	if err := s.sendInvitation(ctx, invitation, token); err != nil {
		return nil, err
	}
	return invitation, nil
}

func (s *Service) RevokeInvitation(ctx context.Context, businessID, invitationID uuid.UUID) error {
	invitation, err := s.repo.InvitationByID(ctx, businessID, invitationID)
	if err != nil {
		return err
	}
	if invitation.Status != InvitationPending {
		return apperrors.Conflict(fmt.Errorf("this invitation is no longer pending"))
	}
	if err := s.repo.UpdateInvitation(ctx, invitation.ID, map[string]any{"status": InvitationRevoked}); err != nil {
		return err
	}
	if user, _ := s.repo.UserByEmail(ctx, invitation.Email); user != nil {
		if member, _ := s.repo.ExistingMembership(ctx, businessID, user.ID); member != nil && member.Status == models.MembershipStatusInvited {
			return s.repo.RemoveMember(ctx, businessID, member.ID)
		}
	}
	return nil
}

type InvitationPreview struct {
	BusinessName string    `json:"business_name"`
	Email        string    `json:"email"`
	Role         string    `json:"role"`
	JobTitle     string    `json:"job_title"`
	Department   string    `json:"department"`
	ExpiresAt    time.Time `json:"expires_at"`
}

func (s *Service) PreviewInvitation(ctx context.Context, token string) (*InvitationPreview, error) {
	invitation, err := s.pendingInvitation(ctx, token)
	if err != nil {
		return nil, err
	}
	businessName, err := s.repo.BusinessName(ctx, invitation.BusinessID)
	if err != nil {
		return nil, err
	}
	return &InvitationPreview{
		BusinessName: businessName, Email: invitation.Email, Role: invitation.Role,
		JobTitle: invitation.JobTitle, Department: invitation.Department, ExpiresAt: invitation.ExpiresAt,
	}, nil
}

func (s *Service) AcceptInvitation(ctx context.Context, userID uuid.UUID, token string) (*models.Business, error) {
	invitation, err := s.pendingInvitation(ctx, token)
	if err != nil {
		return nil, err
	}
	user, err := s.repo.UserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(strings.TrimSpace(user.Email), invitation.Email) {
		return nil, apperrors.Forbidden(fmt.Errorf("this invitation belongs to a different email address"))
	}
	seats, err := s.SeatUsage(ctx, invitation.BusinessID)
	if err != nil {
		return nil, err
	}
	if !seats.Subscribed {
		return nil, apperrors.Conflict(fmt.Errorf("this workspace needs an active subscription before staff can join"))
	}
	if seats.Limit > 0 && seats.Used > int64(seats.Limit) {
		return nil, apperrors.Conflict(fmt.Errorf("this account has no free staff seat; ask the owner to upgrade the plan"))
	}
	member := &models.BusinessMember{
		UserID: userID, BusinessID: invitation.BusinessID,
		Role: models.BusinessRole(invitation.Role), Status: models.MembershipStatusActive,
		Permissions: invitation.Permissions, JobTitle: invitation.JobTitle,
		Department: invitation.Department,
	}
	if err := s.repo.AcceptInvitation(ctx, invitation, member); err != nil {
		return nil, err
	}
	var business models.Business
	if err := s.repo.DB().WithContext(ctx).First(&business, "id = ?", invitation.BusinessID).Error; err != nil {
		return nil, err
	}
	return &business, nil
}

func (s *Service) pendingInvitation(ctx context.Context, token string) (*Invitation, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, apperrors.Invalid(fmt.Errorf("invitation token is required"))
	}
	invitation, err := s.repo.InvitationByTokenHash(ctx, hashToken(token))
	if err != nil {
		return nil, err
	}
	if invitation.Status != InvitationPending || invitation.ExpiresAt.Before(time.Now().UTC()) {
		return nil, apperrors.Conflict(fmt.Errorf("this invitation has expired or is no longer valid"))
	}
	return invitation, nil
}

func (s *Service) UpdateMember(ctx context.Context, actorID, businessID, memberID uuid.UUID, in UpdateMemberInput) (*MemberView, error) {
	member, err := s.repo.MemberByID(ctx, businessID, memberID)
	if err != nil {
		return nil, err
	}
	if member.Role == string(models.BusinessRoleOwner) && member.UserID != actorID {
		if in.Role != nil || (in.Status != nil && *in.Status != string(models.MembershipStatusActive)) {
			return nil, apperrors.Forbidden(fmt.Errorf("the workspace owner cannot be changed by another member"))
		}
	}
	if member.UserID == actorID && in.Status != nil && *in.Status != string(models.MembershipStatusActive) {
		return nil, apperrors.Conflict(fmt.Errorf("you cannot remove or suspend your own access"))
	}
	updates := map[string]any{}
	if in.Role != nil {
		updates["role"] = normalizeRole(*in.Role)
	}
	if in.Permissions != nil {
		role := member.Role
		if in.Role != nil {
			role = normalizeRole(*in.Role)
		}
		permissions, err := normalizePermissions(role, *in.Permissions)
		if err != nil {
			return nil, err
		}
		updates["permissions"] = permissions
	}
	if in.JobTitle != nil {
		updates["job_title"] = strings.TrimSpace(*in.JobTitle)
	}
	if in.Department != nil {
		updates["department"] = strings.TrimSpace(*in.Department)
	}
	if in.Status != nil {
		status := strings.ToLower(strings.TrimSpace(*in.Status))
		if status != string(models.MembershipStatusActive) && status != string(models.MembershipStatusSuspended) && status != string(models.MembershipStatusRemoved) {
			return nil, apperrors.Invalid(fmt.Errorf("status must be active, suspended or removed"))
		}
		if member.Role == string(models.BusinessRoleOwner) && status != string(models.MembershipStatusActive) {
			return nil, apperrors.Conflict(fmt.Errorf("the workspace owner cannot be suspended or removed"))
		}
		updates["status"] = status
	}
	if len(updates) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one staff field must be provided"))
	}
	if err := s.repo.UpdateMember(ctx, businessID, memberID, updates); err != nil {
		return nil, err
	}
	return s.repo.MemberByID(ctx, businessID, memberID)
}

func (s *Service) RemoveMember(ctx context.Context, actorID, businessID, memberID uuid.UUID) error {
	member, err := s.repo.MemberByID(ctx, businessID, memberID)
	if err != nil {
		return err
	}
	if member.UserID == actorID {
		return apperrors.Conflict(fmt.Errorf("you cannot remove your own access"))
	}
	if member.Role == string(models.BusinessRoleOwner) {
		return apperrors.Conflict(fmt.Errorf("the workspace owner cannot be removed"))
	}
	return s.repo.RemoveMember(ctx, businessID, memberID)
}

func (s *Service) ListJobs(ctx context.Context, businessID uuid.UUID, filter JobFilter) ([]JobView, int64, error) {
	if filter.Limit <= 0 || filter.Limit > 100 {
		filter.Limit = 20
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	return s.repo.ListJobs(ctx, businessID, filter)
}

func (s *Service) CreateJob(ctx context.Context, actorID, businessID uuid.UUID, in CreateJobInput) (*Job, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" || len(title) > 200 {
		return nil, apperrors.Invalid(fmt.Errorf("a job title is required"))
	}
	if in.AssigneeID != nil {
		ok, err := s.repo.MemberExists(ctx, businessID, *in.AssigneeID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperrors.Invalid(fmt.Errorf("assignee is not an active member of this workspace"))
		}
	}
	priority := strings.ToLower(strings.TrimSpace(in.Priority))
	if priority == "" {
		priority = "normal"
	}
	if priority != "low" && priority != "normal" && priority != "high" && priority != "urgent" {
		return nil, apperrors.Invalid(fmt.Errorf("priority must be low, normal, high or urgent"))
	}
	jobType := strings.ToLower(strings.TrimSpace(in.JobType))
	if jobType == "" {
		jobType = "general"
	}
	job := &Job{
		ID: uuid.New(), BusinessID: businessID, Title: title,
		Description: strings.TrimSpace(in.Description), JobType: jobType,
		Status: "open", Priority: priority, AssigneeID: in.AssigneeID,
		CreatedBy: &actorID, RelatedType: strings.ToLower(strings.TrimSpace(in.RelatedType)),
		RelatedID: in.RelatedID, DueAt: in.DueAt,
	}
	if err := s.repo.CreateJob(ctx, job); err != nil {
		return nil, err
	}
	return job, nil
}

func (s *Service) UpdateJob(ctx context.Context, businessID, jobID uuid.UUID, in UpdateJobInput) (*Job, error) {
	updates := map[string]any{}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			return nil, apperrors.Invalid(fmt.Errorf("job title cannot be empty"))
		}
		updates["title"] = title
	}
	if in.Description != nil {
		updates["description"] = strings.TrimSpace(*in.Description)
	}
	if in.Priority != nil {
		priority := strings.ToLower(strings.TrimSpace(*in.Priority))
		updates["priority"] = priority
	}
	if in.AssigneeID != nil {
		ok, err := s.repo.MemberExists(ctx, businessID, *in.AssigneeID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperrors.Invalid(fmt.Errorf("assignee is not an active member of this workspace"))
		}
		updates["assignee_id"] = *in.AssigneeID
	}
	if in.DueAt != nil {
		updates["due_at"] = in.DueAt
	}
	if in.Status != nil {
		status := strings.ToLower(strings.TrimSpace(*in.Status))
		switch status {
		case "open", "in_progress", "blocked", "completed", "cancelled":
		default:
			return nil, apperrors.Invalid(fmt.Errorf("invalid job status"))
		}
		updates["status"] = status
		if status == "completed" {
			now := time.Now().UTC()
			updates["completed_at"] = now
		}
	}
	if len(updates) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one job field must be provided"))
	}
	return s.repo.UpdateJob(ctx, businessID, jobID, updates)
}

func (s *Service) CancelJob(ctx context.Context, businessID, jobID uuid.UUID) (*Job, error) {
	return s.repo.UpdateJob(ctx, businessID, jobID, map[string]any{"status": "cancelled"})
}

func (s *Service) sendInvitation(ctx context.Context, invitation *Invitation, token string) error {
	if s.mailer == nil {
		return nil
	}
	businessName, err := s.repo.BusinessName(ctx, invitation.BusinessID)
	if err != nil {
		return err
	}
	link := s.frontendURL + "/staff/accept?token=" + token
	text := fmt.Sprintf(
		"%s invited you to join %s on BizUp as %s.\n\nOpen this link to accept:\n%s\n\nThis invitation expires on %s.",
		strings.TrimSpace(invitation.FirstName+" "+invitation.LastName), businessName,
		invitation.Role, link, invitation.ExpiresAt.Format("2 January 2006"),
	)
	if err := s.mailer.Send(ctx, email.Message{
		To: invitation.Email, Subject: "You are invited to " + businessName + " on BizUp", Text: text,
	}); err != nil {
		return fmt.Errorf("send staff invitation: %w", err)
	}
	return nil
}

func newInvitationToken() (string, string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", "", fmt.Errorf("generate invitation token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(buffer)
	return token, hashToken(token), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
