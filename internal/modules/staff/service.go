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
	"golang.org/x/crypto/bcrypt"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/access"
	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/validator"
)

const invitationTTL = 7 * 24 * time.Hour

type SeatPolicy interface {
	StaffAllowance(context.Context, uuid.UUID) (limit int, planName string, subscribed bool, err error)
}

// AccessResolver is the business service's workspace resolution. Invitations
// and member changes validate the actor's live role/permissions through it
// instead of trusting a stale session or client-supplied role.
type AccessResolver interface {
	ResolveWorkspace(context.Context, uuid.UUID, uuid.UUID) (*access.WorkspaceAccess, error)
	InvalidateMembership(context.Context, uuid.UUID, uuid.UUID)
}

type Config struct {
	FrontendURL string
}

type Service struct {
	repo        *Repository
	seats       SeatPolicy
	mailer      email.Sender
	access      AccessResolver
	frontendURL string
}

func New(repo *Repository, seats SeatPolicy, mailer email.Sender, resolver AccessResolver, cfg Config) *Service {
	return &Service{
		repo: repo, seats: seats, mailer: mailer, access: resolver,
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
	Members     []MemberView     `json:"members"`
	Invitations []InvitationView `json:"invitations"`
	Seats       SeatUsage        `json:"seats"`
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

type ClaimInput struct {
	FirstName string
	LastName  string
	Password  string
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

func normalizeRole(value string) (models.BusinessRole, error) {
	role := models.BusinessRole(strings.ToLower(strings.TrimSpace(value)))
	if role == "" {
		role = models.BusinessRoleStaff
	}
	if !access.ValidRole(role) {
		return "", apperrors.Invalid(fmt.Errorf("unknown role %q", value))
	}
	if role == models.BusinessRoleOwner {
		return "", apperrors.Invalid(fmt.Errorf("the owner role cannot be assigned"))
	}
	return role, nil
}

func (s *Service) workspace(ctx context.Context, userID, businessID uuid.UUID, permission access.Permission) (*access.WorkspaceAccess, error) {
	if s.access == nil {
		return nil, fmt.Errorf("workspace access resolver is not configured")
	}
	workspace, err := s.access.ResolveWorkspace(ctx, userID, businessID)
	if err != nil {
		return nil, err
	}
	if workspace == nil || workspace.Status != models.MembershipStatusActive || workspace.JoinedAt == nil {
		return nil, apperrors.WithCode(apperrors.NotFound(nil), "workspace_not_found", "Workspace not found")
	}
	if permission != "" && !workspace.Has(permission) {
		return nil, apperrors.WithCode(
			apperrors.Forbidden(fmt.Errorf("your role does not include %s", permission)),
			"permission_denied",
			"Your role does not include access to this action.",
		)
	}
	return workspace, nil
}

func (s *Service) SeatUsage(ctx context.Context, businessID uuid.UUID) (SeatUsage, error) {
	// Seats belong to this business only. A person who also works in another
	// business does not consume or share seats across businesses.
	staffCount, err := s.repo.CountDistinctStaff(ctx, businessID)
	if err != nil {
		return SeatUsage{}, err
	}
	pending, err := s.repo.CountPendingInvitations(ctx, businessID)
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

func (s *Service) Invite(ctx context.Context, actorID, businessID uuid.UUID, in CreateInvitationInput) (*InvitationView, error) {
	actor, err := s.workspace(ctx, actorID, businessID, access.StaffInvite)
	if err != nil {
		return nil, err
	}
	emailAddress := strings.ToLower(strings.TrimSpace(in.Email))
	if _, err := validator.NormalizeEmail(emailAddress); err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("a valid email address is required"))
	}
	firstName := strings.TrimSpace(in.FirstName)
	lastName := strings.TrimSpace(in.LastName)
	role, err := normalizeRole(in.Role)
	if err != nil {
		return nil, err
	}
	if !access.CanAssignRole(actor.Role, role) {
		return nil, apperrors.WithCode(
			apperrors.Forbidden(fmt.Errorf("you cannot invite a %s", role)),
			"role_not_assignable",
			"You cannot assign that role.",
		)
	}
	permissions, err := access.NormalizeExtras(in.Permissions)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	for _, permission := range permissions {
		if access.IsRevocation(permission) {
			continue
		}
		if !actor.Has(access.Permission(permission)) {
			return nil, apperrors.WithCode(
				apperrors.Forbidden(fmt.Errorf("you cannot grant %s", permission)),
				"permission_not_assignable",
				"You cannot grant a permission you do not have.",
			)
		}
	}

	seats, err := s.SeatUsage(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if !seats.Subscribed {
		return nil, apperrors.WithCode(
			apperrors.Conflict(fmt.Errorf("choose a subscription plan before inviting staff")),
			"staff_plan_required",
			"Choose a paid plan before you invite staff.",
		)
	}
	if seats.Limit > 0 && seats.Used >= int64(seats.Limit) {
		return nil, apperrors.WithCode(
			apperrors.Conflict(fmt.Errorf("your %s plan includes %d staff seat%s; upgrade your plan to invite more", seats.PlanName, seats.Limit, map[bool]string{true: "", false: "s"}[seats.Limit == 1])),
			"staff_seat_limit",
			fmt.Sprintf("Your %s plan is full: %d of %d seats are used. Upgrade your plan to invite more people.", seats.PlanName, seats.Used, seats.Limit),
		)
	}

	user, err := s.repo.UserByEmail(ctx, emailAddress)
	if err != nil {
		return nil, err
	}
	createdStub := false
	if user == nil {
		if firstName == "" || lastName == "" {
			return nil, apperrors.Invalid(fmt.Errorf("first and last name are required for a new account"))
		}
		user, err = s.repo.CreateStub(ctx, firstName, lastName, emailAddress)
		if err != nil {
			return nil, err
		}
		createdStub = true
	}
	if user == nil {
		return nil, fmt.Errorf("could not prepare invited account")
	}
	existing, err := s.repo.ExistingMembership(ctx, businessID, user.ID)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Status != models.MembershipStatusRemoved {
		return nil, apperrors.WithCode(
			apperrors.Conflict(fmt.Errorf("this person is already a member or has a pending invitation")),
			"staff_already_invited",
			"This email is already a member of this workspace or has a pending invitation. Resend the invitation instead.",
		)
	}
	if err := s.repo.InvitedMembership(ctx, businessID, user.ID, actorID, string(role), permissions, strings.TrimSpace(in.JobTitle), strings.TrimSpace(in.Department)); err != nil {
		if createdStub {
			_ = s.repo.DB().WithContext(ctx).Delete(user).Error
		}
		return nil, err
	}

	token, hash, err := newInvitationToken()
	if err != nil {
		return nil, err
	}
	invitation := &models.BusinessInvitation{
		ID: uuid.New(), BusinessID: businessID, UserID: user.ID,
		TokenHash: hash, Role: role, Permissions: mustJSON(permissions),
		Status: models.InvitationStatusPending, InvitedBy: actorID,
		ExpiresAt: time.Now().UTC().Add(invitationTTL),
	}
	if err := s.repo.CreateInvitation(ctx, invitation); err != nil {
		_ = s.repo.RemoveInvitedMembership(ctx, businessID, user.ID)
		return nil, err
	}
	if err := s.sendInvitation(ctx, invitation.ID, businessID, user, role, token); err != nil {
		_ = s.repo.UpdateInvitation(ctx, invitation.ID, map[string]any{"status": InvitationRevoked})
		_ = s.repo.RemoveInvitedMembership(ctx, businessID, user.ID)
		return nil, err
	}
	_ = s.repo.RecordAudit(ctx, businessID, &actorID, &user.ID, "invitation.created", map[string]any{
		"invitation_id": invitation.ID, "role": role, "email": emailAddress,
	})
	view, err := s.repo.InvitationByID(ctx, businessID, invitation.ID)
	if err != nil {
		return nil, err
	}
	return view, nil
}

func (s *Service) ResendInvitation(ctx context.Context, actorID, businessID, invitationID uuid.UUID) (*InvitationView, error) {
	actor, err := s.workspace(ctx, actorID, businessID, access.StaffInvite)
	if err != nil {
		return nil, err
	}
	invitation, err := s.repo.InvitationByID(ctx, businessID, invitationID)
	if err != nil {
		return nil, err
	}
	if invitation.Status != InvitationPending {
		return nil, apperrors.Conflict(fmt.Errorf("this invitation is no longer pending"))
	}
	if !access.CanAssignRole(actor.Role, models.BusinessRole(invitation.Role)) {
		return nil, apperrors.Forbidden(fmt.Errorf("you cannot resend this invitation"))
	}
	token, hash, err := newInvitationToken()
	if err != nil {
		return nil, err
	}
	expires := time.Now().UTC().Add(invitationTTL)
	if err := s.repo.UpdateInvitation(ctx, invitationID, map[string]any{"token_hash": hash, "expires_at": expires}); err != nil {
		return nil, err
	}
	user, err := s.repo.UserByID(ctx, invitation.UserID)
	if err != nil {
		return nil, err
	}
	if err := s.sendInvitation(ctx, invitationID, businessID, user, models.BusinessRole(invitation.Role), token); err != nil {
		return nil, err
	}
	_ = s.repo.RecordAudit(ctx, businessID, &actorID, &invitation.UserID, "invitation.resent", map[string]any{
		"invitation_id": invitationID, "expires_at": expires,
	})
	return s.repo.InvitationByID(ctx, businessID, invitationID)
}

func (s *Service) RevokeInvitation(ctx context.Context, actorID, businessID, invitationID uuid.UUID) error {
	actor, err := s.workspace(ctx, actorID, businessID, access.StaffInvite)
	if err != nil {
		return err
	}
	invitation, err := s.repo.InvitationByID(ctx, businessID, invitationID)
	if err != nil {
		return err
	}
	if invitation.Status != InvitationPending {
		return apperrors.Conflict(fmt.Errorf("this invitation is no longer pending"))
	}
	if !access.CanAssignRole(actor.Role, models.BusinessRole(invitation.Role)) && invitation.InvitedBy != actorID {
		return apperrors.Forbidden(fmt.Errorf("you cannot revoke this invitation"))
	}
	if err := s.repo.UpdateInvitation(ctx, invitationID, map[string]any{"status": InvitationRevoked}); err != nil {
		return err
	}
	if err := s.repo.RemoveInvitedMembership(ctx, businessID, invitation.UserID); err != nil {
		return err
	}
	s.invalidateMembership(ctx, businessID, invitation.UserID)
	return s.repo.RecordAudit(ctx, businessID, &actorID, &invitation.UserID, "invitation.revoked", map[string]any{
		"invitation_id": invitationID,
	})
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
	user, err := s.repo.UserByID(ctx, invitation.UserID)
	if err != nil {
		return nil, err
	}
	return &InvitationPreview{
		BusinessID: invitation.BusinessID, BusinessName: businessName,
		Email: invitation.Email, FirstName: invitation.FirstName, LastName: invitation.LastName,
		Role: invitation.Role, JobTitle: invitation.JobTitle, Department: invitation.Department,
		RequiresPassword: user.PasswordHash == nil && user.GoogleSubject == nil,
		ExpiresAt:        invitation.ExpiresAt,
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
		return nil, apperrors.WithCode(
			apperrors.Forbidden(fmt.Errorf("this invitation belongs to a different email address")),
			"invitation_email_mismatch",
			"This invitation was sent to a different email address.",
		)
	}
	if err := s.checkSeat(ctx, invitation.BusinessID); err != nil {
		return nil, err
	}
	if err := s.repo.AcceptInvitation(ctx, invitation.ID); err != nil {
		return nil, err
	}
	s.invalidateMembership(ctx, invitation.BusinessID, userID)
	return s.business(ctx, invitation.BusinessID)
}

// ClaimAndAccept lets a brand-new invited person set a password and accept in
// one step. Existing accounts must sign in first; Google-linked stubs use
// Google sign-in so their identity is verified by the provider.
func (s *Service) ClaimAndAccept(ctx context.Context, token string, in ClaimInput) (*models.User, *models.Business, error) {
	invitation, err := s.pendingInvitation(ctx, token)
	if err != nil {
		return nil, nil, err
	}
	user, err := s.repo.UserByID(ctx, invitation.UserID)
	if err != nil {
		return nil, nil, err
	}
	if user.PasswordHash != nil {
		return nil, nil, apperrors.WithCode(
			apperrors.UnauthenticatedWithPublicMessage(
				fmt.Errorf("this account already has a password"), "Sign in to accept this invitation.",
			),
			"sign_in_required", "Sign in to accept this invitation.",
		)
	}
	if user.GoogleSubject != nil {
		return nil, nil, apperrors.WithCode(
			apperrors.UnauthenticatedWithPublicMessage(
				fmt.Errorf("this account uses Google sign-in"), "Sign in with Google to accept this invitation.",
			),
			"google_sign_in_required", "Sign in with Google to accept this invitation.",
		)
	}
	if err := validator.ValidatePassword(in.Password); err != nil {
		return nil, nil, apperrors.Invalid(err)
	}
	firstName := strings.TrimSpace(in.FirstName)
	lastName := strings.TrimSpace(in.LastName)
	if firstName == "" || len(firstName) > 100 || lastName == "" || len(lastName) > 100 {
		return nil, nil, apperrors.Invalid(fmt.Errorf("first and last name are required"))
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(in.Password), 12)
	if err != nil {
		return nil, nil, fmt.Errorf("hash password: %w", err)
	}
	if err := s.repo.ClaimStub(ctx, user.ID, string(passwordHash), firstName, lastName); err != nil {
		return nil, nil, err
	}
	if err := s.checkSeat(ctx, invitation.BusinessID); err != nil {
		return nil, nil, err
	}
	if err := s.repo.AcceptInvitation(ctx, invitation.ID); err != nil {
		return nil, nil, err
	}
	s.invalidateMembership(ctx, invitation.BusinessID, user.ID)
	user, err = s.repo.UserByID(ctx, user.ID)
	if err != nil {
		return nil, nil, err
	}
	business, err := s.business(ctx, invitation.BusinessID)
	if err != nil {
		return nil, nil, err
	}
	return user, business, nil
}

// AcceptInvitationByID is the signed-in pending-invitation flow. The list page
// only knows invitation IDs, so ownership is rechecked here before accepting.
func (s *Service) AcceptInvitationByID(ctx context.Context, userID, invitationID uuid.UUID) (*models.Business, error) {
	pending, err := s.repo.PendingInvitationsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	found := false
	var businessID uuid.UUID
	for _, invitation := range pending {
		if invitation.ID == invitationID {
			found = true
			businessID = invitation.BusinessID
			break
		}
	}
	if !found {
		return nil, apperrors.NotFound(fmt.Errorf("invitation not found"))
	}
	if err := s.checkSeat(ctx, businessID); err != nil {
		return nil, err
	}
	if err := s.repo.AcceptInvitation(ctx, invitationID); err != nil {
		return nil, err
	}
	s.invalidateMembership(ctx, businessID, userID)
	return s.business(ctx, businessID)
}

func (s *Service) DeclineInvitation(ctx context.Context, userID, invitationID uuid.UUID) error {
	return s.repo.DeclineInvitation(ctx, invitationID, userID)
}

func (s *Service) PendingInvitations(ctx context.Context, userID uuid.UUID) ([]PendingInvitation, error) {
	return s.repo.PendingInvitationsForUser(ctx, userID)
}

func (s *Service) Context(ctx context.Context, userID uuid.UUID) (*MeContext, error) {
	user, err := s.repo.UserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.ContextMemberships(ctx, userID)
	if err != nil {
		return nil, err
	}
	memberships := make([]ContextMembership, 0, len(rows))
	for _, row := range rows {
		extras := []string{}
		if len(row.Permissions) > 0 {
			_ = json.Unmarshal(row.Permissions, &extras)
		}
		effective := access.Effective(models.BusinessRole(row.Role), extras)
		permissions := make([]string, len(effective))
		for index, permission := range effective {
			permissions[index] = string(permission)
		}
		memberships = append(memberships, ContextMembership{
			BusinessID: row.BusinessID, BusinessName: row.BusinessName,
			BusinessType: row.BusinessType, Currency: row.Currency,
			Role: row.Role, Status: row.Status, Permissions: permissions, JoinedAt: row.JoinedAt,
		})
	}
	pending, err := s.repo.PendingInvitationsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &MeContext{
		User: MeContextUser{
			ID: user.ID, FirstName: user.FirstName, LastName: user.LastName,
			Email: user.Email, EmailVerifiedAt: user.EmailVerifiedAt, Phone: user.Phone,
		},
		Memberships: memberships, PendingInvitations: int64(len(pending)),
	}, nil
}

func (s *Service) UpdateMember(ctx context.Context, actorID, businessID, memberID uuid.UUID, in UpdateMemberInput) (*MemberView, error) {
	actor, err := s.workspace(ctx, actorID, businessID, access.StaffManage)
	if err != nil {
		return nil, err
	}
	member, err := s.repo.MemberByID(ctx, businessID, memberID)
	if err != nil {
		return nil, err
	}
	targetRole := models.BusinessRole(member.Role)
	if member.UserID == actorID {
		if in.Role != nil || in.Permissions != nil || in.Status != nil {
			return nil, apperrors.Invalid(fmt.Errorf("you cannot change your own role, permissions or status"))
		}
	} else {
		if targetRole == models.BusinessRoleOwner || access.Rank(actor.Role) <= access.Rank(targetRole) {
			return nil, apperrors.WithCode(
				apperrors.Forbidden(fmt.Errorf("you cannot manage a %s", targetRole)),
				"role_not_manageable",
				"You cannot manage a member at or above your role.",
			)
		}
	}
	updates := map[string]any{}
	audit := map[string]any{}
	if in.Role != nil {
		role, err := normalizeRole(*in.Role)
		if err != nil {
			return nil, err
		}
		if !access.CanAssignRole(actor.Role, role) {
			return nil, apperrors.WithCode(
				apperrors.Forbidden(fmt.Errorf("you cannot assign the %s role", role)),
				"role_not_assignable", "You cannot assign that role.",
			)
		}
		updates["role"] = role
		audit["role"] = role
	}
	if in.Permissions != nil {
		permissions, err := access.NormalizeExtras(*in.Permissions)
		if err != nil {
			return nil, apperrors.Invalid(err)
		}
		for _, permission := range permissions {
			if access.IsRevocation(permission) {
				continue
			}
			if !actor.Has(access.Permission(permission)) {
				return nil, apperrors.WithCode(
					apperrors.Forbidden(fmt.Errorf("you cannot grant %s", permission)),
					"permission_not_assignable",
					"You cannot grant a permission you do not have.",
				)
			}
		}
		updates["permissions"] = mustJSON(permissions)
		audit["permissions"] = permissions
	}
	if in.JobTitle != nil {
		updates["job_title"] = strings.TrimSpace(*in.JobTitle)
	}
	if in.Department != nil {
		updates["department"] = strings.TrimSpace(*in.Department)
	}
	if in.Status != nil {
		status := models.MembershipStatus(strings.ToLower(strings.TrimSpace(*in.Status)))
		switch status {
		case models.MembershipStatusActive, models.MembershipStatusSuspended, models.MembershipStatusRemoved:
		default:
			return nil, apperrors.Invalid(fmt.Errorf("status must be active, suspended or removed"))
		}
		if targetRole == models.BusinessRoleOwner && status != models.MembershipStatusActive {
			return nil, apperrors.Conflict(fmt.Errorf("the workspace owner cannot be suspended or removed"))
		}
		if status != models.MembershipStatusActive {
			owners, err := s.repo.CountOwners(ctx, businessID)
			if err != nil {
				return nil, err
			}
			if owners <= 1 {
				return nil, apperrors.Conflict(fmt.Errorf("a workspace must always have at least one owner"))
			}
		}
		updates["status"] = status
		audit["status"] = status
	}
	if len(updates) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one staff field must be provided"))
	}
	if err := s.repo.UpdateMember(ctx, businessID, memberID, updates); err != nil {
		return nil, err
	}
	s.invalidateMembership(ctx, businessID, member.UserID)
	_ = s.repo.RecordAudit(ctx, businessID, &actorID, &member.UserID, "staff.member_updated", audit)
	return s.repo.MemberByID(ctx, businessID, memberID)
}

func (s *Service) RemoveMember(ctx context.Context, actorID, businessID, memberID uuid.UUID) error {
	actor, err := s.workspace(ctx, actorID, businessID, access.StaffManage)
	if err != nil {
		return err
	}
	member, err := s.repo.MemberByID(ctx, businessID, memberID)
	if err != nil {
		return err
	}
	if member.UserID == actorID {
		return apperrors.Conflict(fmt.Errorf("you cannot remove your own access"))
	}
	targetRole := models.BusinessRole(member.Role)
	if targetRole == models.BusinessRoleOwner {
		return apperrors.Conflict(fmt.Errorf("the workspace owner cannot be removed"))
	}
	if access.Rank(actor.Role) <= access.Rank(targetRole) {
		return apperrors.WithCode(
			apperrors.Forbidden(fmt.Errorf("you cannot remove a %s", targetRole)),
			"role_not_manageable", "You cannot remove a member at or above your role.",
		)
	}
	if err := s.repo.RemoveMember(ctx, businessID, memberID); err != nil {
		return err
	}
	s.invalidateMembership(ctx, businessID, member.UserID)
	return s.repo.RecordAudit(ctx, businessID, &actorID, &member.UserID, "staff.member_removed", map[string]any{
		"role": targetRole,
	})
}

// checkSeat enforces the business seat limit when an invitation is accepted.
// An expired subscription must not block an already-issued invitation: staff
// management stays available while the owner renews the plan.
func (s *Service) checkSeat(ctx context.Context, businessID uuid.UUID) error {
	seats, err := s.SeatUsage(ctx, businessID)
	if err != nil {
		return err
	}
	if seats.Limit > 0 && seats.Used > int64(seats.Limit) {
		return apperrors.Conflict(fmt.Errorf("this business has no free staff seat; ask the owner to upgrade the plan"))
	}
	return nil
}

func (s *Service) invalidateMembership(ctx context.Context, businessID, userID uuid.UUID) {
	if s.access != nil {
		s.access.InvalidateMembership(ctx, businessID, userID)
	}
}

func (s *Service) business(ctx context.Context, businessID uuid.UUID) (*models.Business, error) {
	var business models.Business
	if err := s.repo.DB().WithContext(ctx).First(&business, "id = ?", businessID).Error; err != nil {
		return nil, err
	}
	return &business, nil
}

func (s *Service) pendingInvitation(ctx context.Context, token string) (*InvitationView, error) {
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
		updates["priority"] = strings.ToLower(strings.TrimSpace(*in.Priority))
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
			updates["completed_at"] = time.Now().UTC()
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

func (s *Service) sendInvitation(ctx context.Context, invitationID, businessID uuid.UUID, user *models.User, role models.BusinessRole, token string) error {
	if s.mailer == nil {
		return nil
	}
	businessName, err := s.repo.BusinessName(ctx, businessID)
	if err != nil {
		return err
	}
	link := s.frontendURL + "/invite/" + token
	inviter := strings.TrimSpace(user.FirstName + " " + user.LastName)
	intro := inviter + " invited you to join " + businessName + " on Biztika as " + string(role) + "."
	expiryLine := "This invitation expires in 7 days."
	footerNote := "You received this email because you were invited to " + businessName + "."
	htmlBody := email.Document(email.DocumentInput{
		StoreKind:  true,
		StoreName:  businessName,
		Title:      businessName,
		Preheader:  intro,
		FooterNote: footerNote,
		Sections: []string{
			email.Heading("You are invited to "+businessName, 24, "left"),
			email.Paragraph(intro, "left"),
			email.Button("Accept invitation", link, "left"),
			email.Paragraph(expiryLine, "left"),
		},
	})
	links := []email.TextLink{}
	if email.IsSafeURL(link) {
		links = append(links, email.TextLink{Label: "Accept invitation", URL: link})
	}
	if err := s.mailer.Send(ctx, email.Message{
		To: user.Email, Subject: "You are invited to " + businessName + " on Biztika",
		HTML: htmlBody,
		Text: email.TextDocument(email.TextInput{
			Heading:    "You are invited to " + businessName,
			Paragraphs: []string{intro, expiryLine}, Links: links, FooterNote: footerNote,
		}),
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

func mustJSON(values []string) models.JSONB {
	encoded, err := json.Marshal(values)
	if err != nil {
		return models.JSONB("[]")
	}
	return models.JSONB(encoded)
}
