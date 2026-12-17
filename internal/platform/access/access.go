package access

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

type Permission string

const (
	CatalogueRead    Permission = "catalogue:read"
	CatalogueWrite   Permission = "catalogue:write"
	SalesRead        Permission = "sales:read"
	SalesWrite       Permission = "sales:write"
	SupportRead      Permission = "support:read"
	SupportWrite     Permission = "support:write"
	FinanceRead      Permission = "finance:read"
	FinanceWrite     Permission = "finance:write"
	ChannelsManage   Permission = "channels:manage"
	StaffRead        Permission = "staff:read"
	StaffInvite      Permission = "staff:invite"
	StaffManage      Permission = "staff:manage"
	BusinessSettings Permission = "business:settings"
	BillingManage    Permission = "billing:manage"
)

var allPermissions = []Permission{
	CatalogueRead, CatalogueWrite, SalesRead, SalesWrite, SupportRead, SupportWrite,
	FinanceRead, FinanceWrite, ChannelsManage, StaffRead, StaffInvite, StaffManage,
	BusinessSettings, BillingManage,
}

var roleDefaults = map[models.BusinessRole][]Permission{
	models.BusinessRoleOwner: allPermissions,
	models.BusinessRoleAdmin: {
		CatalogueRead, CatalogueWrite, SalesRead, SalesWrite, SupportRead, SupportWrite,
		FinanceRead, FinanceWrite, ChannelsManage, StaffRead, StaffInvite, StaffManage,
		BusinessSettings,
	},
	models.BusinessRoleManager: {
		CatalogueRead, CatalogueWrite, SalesRead, SalesWrite, SupportRead, SupportWrite,
		FinanceRead, ChannelsManage, StaffRead, BusinessSettings,
	},
	models.BusinessRoleSales: {
		CatalogueRead, CatalogueWrite, SalesRead, SalesWrite, SupportRead, SupportWrite,
	},
	models.BusinessRoleSupport: {
		CatalogueRead, SalesRead, SupportRead, SupportWrite,
	},
	models.BusinessRoleCatalogue: {
		CatalogueRead, CatalogueWrite,
	},
	models.BusinessRoleFinance: {
		FinanceRead, FinanceWrite, SalesRead,
	},
	models.BusinessRoleStaff: {
		CatalogueRead, SalesRead,
	},
}

var roleRank = map[models.BusinessRole]int{
	models.BusinessRoleOwner:     4,
	models.BusinessRoleAdmin:     3,
	models.BusinessRoleManager:   2,
	models.BusinessRoleSales:     1,
	models.BusinessRoleSupport:   1,
	models.BusinessRoleCatalogue: 1,
	models.BusinessRoleFinance:   1,
	models.BusinessRoleStaff:     1,
}

// RevocationPrefix marks an entry in a member's extras that removes a role
// default. Owners can therefore narrow a role for one person without having to
// invent a custom role; the stored token is "!permission".
const RevocationPrefix = "!"

func IsRevocation(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), RevocationPrefix)
}

var legacyPermissions = map[string][]Permission{
	"dashboard":   {CatalogueRead, SalesRead, SupportRead},
	"orders":      {SalesRead, SalesWrite},
	"customers":   {SalesRead, SalesWrite, SupportRead},
	"products":    {CatalogueRead, CatalogueWrite},
	"inbox":       {SupportRead, SupportWrite},
	"automations": {ChannelsManage},
	"billing":     {FinanceRead, FinanceWrite},
	"staff":       {StaffRead},
	"jobs":        {},
	"reports":     {FinanceRead},
	"settings":    {BusinessSettings},
}

func All() []Permission {
	result := make([]Permission, len(allPermissions))
	copy(result, allPermissions)
	return result
}

func Defaults(role models.BusinessRole) []Permission {
	result := make([]Permission, len(roleDefaults[role]))
	copy(result, roleDefaults[role])
	return result
}

func Rank(role models.BusinessRole) int { return roleRank[role] }

func ValidRole(role models.BusinessRole) bool {
	_, ok := roleRank[role]
	return ok
}

func ValidPermission(value string) bool {
	for _, permission := range allPermissions {
		if string(permission) == value {
			return true
		}
	}
	_, legacy := legacyPermissions[value]
	return legacy
}

// Effective merges role defaults with extra grants and revocations. Entries
// prefixed with "!" remove a permission from the defaults. Unknown values are
// ignored but legacy coarse permission names from the first staff release are
// mapped. Revocations are applied after grants so a narrowed role always wins.
func Effective(role models.BusinessRole, extras []string) []Permission {
	seen := make(map[Permission]bool)
	for _, permission := range roleDefaults[role] {
		seen[permission] = true
	}
	for _, value := range extras {
		value = strings.TrimSpace(value)
		if value == "" || IsRevocation(value) {
			continue
		}
		if mapped, ok := legacyPermissions[value]; ok {
			for _, permission := range mapped {
				seen[permission] = true
			}
			continue
		}
		permission := Permission(value)
		for _, known := range allPermissions {
			if permission == known {
				seen[permission] = true
				break
			}
		}
	}
	for _, value := range extras {
		value = strings.TrimSpace(value)
		if !IsRevocation(value) {
			continue
		}
		permission := Permission(strings.TrimPrefix(value, RevocationPrefix))
		for _, known := range allPermissions {
			if permission == known {
				delete(seen, permission)
				break
			}
		}
	}
	result := make([]Permission, 0, len(seen))
	for permission := range seen {
		result = append(result, permission)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func Has(role models.BusinessRole, extras []string, required Permission) bool {
	for _, permission := range Effective(role, extras) {
		if permission == required {
			return true
		}
	}
	return false
}

// NormalizeExtras validates the per-member overrides. A value prefixed with
// "!" revokes a role default; every other value is an extra grant.
func NormalizeExtras(values []string) ([]string, error) {
	grants := make(map[string]bool)
	revocations := make(map[string]bool)
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		revoked := IsRevocation(value)
		name := strings.TrimPrefix(value, RevocationPrefix)
		if !ValidPermission(name) {
			return nil, fmt.Errorf("unknown permission %q", name)
		}
		if _, legacy := legacyPermissions[name]; legacy {
			// The UI and API use the canonical names only.
			return nil, fmt.Errorf("permission %q is deprecated", name)
		}
		if revoked {
			revocations[name] = true
			continue
		}
		grants[name] = true
	}
	result := make([]string, 0, len(grants)+len(revocations))
	for name := range revocations {
		if grants[name] {
			return nil, fmt.Errorf("permission %q cannot be granted and revoked", name)
		}
		result = append(result, RevocationPrefix+name)
	}
	for name := range grants {
		result = append(result, name)
	}
	sort.Strings(result)
	return result, nil
}

func CanAssignRole(actor, target models.BusinessRole) bool {
	if target == models.BusinessRoleOwner || !ValidRole(target) {
		return false
	}
	if target == models.BusinessRoleAdmin && actor != models.BusinessRoleOwner {
		return false
	}
	return Rank(target) < Rank(actor)
}

// BusinessEntitlements is the subscription state of one business. It is always
// resolved from the business's own subscription row, never from the owner's or
// a member's other businesses.
type BusinessEntitlements struct {
	BusinessID       uuid.UUID       `json:"business_id"`
	Subscribed       bool            `json:"subscribed"`
	Status           string          `json:"status"`
	PlanID           string          `json:"plan_id,omitempty"`
	PlanName         string          `json:"plan_name"`
	PlanSlug         string          `json:"plan_slug,omitempty"`
	Limits           map[string]int  `json:"limits,omitempty"`
	Features         map[string]bool `json:"features,omitempty"`
	CurrentPeriodEnd *time.Time      `json:"current_period_end,omitempty"`
	TrialEndsAt      *time.Time      `json:"trial_ends_at,omitempty"`
	CancelledAt      *time.Time      `json:"cancelled_at,omitempty"`
}

// HasFeature reports whether an active subscription grants the named feature
// flag (for example "advanced_analytics").
func (e *BusinessEntitlements) HasFeature(key string) bool {
	if e == nil || !e.Subscribed || e.Features == nil {
		return false
	}
	return e.Features[key]
}

type WorkspaceAccess struct {
	MembershipID   uuid.UUID
	UserID         uuid.UUID
	BusinessID     uuid.UUID
	Role           models.BusinessRole
	Status         models.MembershipStatus
	BusinessStatus models.BusinessStatus
	Permissions    []string
	JoinedAt       *time.Time
}

func (workspace WorkspaceAccess) Has(permission Permission) bool {
	for _, granted := range workspace.Permissions {
		if granted == string(permission) {
			return true
		}
	}
	return false
}

func AssignableRoles(actor models.BusinessRole) []models.BusinessRole {
	result := make([]models.BusinessRole, 0, 6)
	for _, role := range []models.BusinessRole{
		models.BusinessRoleAdmin, models.BusinessRoleManager, models.BusinessRoleSales,
		models.BusinessRoleSupport, models.BusinessRoleCatalogue, models.BusinessRoleFinance,
		models.BusinessRoleStaff,
	} {
		if CanAssignRole(actor, role) {
			result = append(result, role)
		}
	}
	return result
}
