package access

import (
	"testing"

	"github.com/kuipid01/bizup/internal/database/models"
)

func TestEffectiveIncludesRoleDefaultsAndExtras(t *testing.T) {
	permissions := Effective(models.BusinessRoleSales, []string{"finance:read"})
	if !contains(permissions, SalesWrite) {
		t.Fatal("sales role defaults were dropped")
	}
	if !contains(permissions, FinanceRead) {
		t.Fatal("extra permission was not granted")
	}
	if contains(permissions, BillingManage) {
		t.Fatal("extra permissions must not silently include owner-only grants")
	}
}

func TestLegacyCoarsePermissionsMapToFineGrained(t *testing.T) {
	permissions := Effective(models.BusinessRoleStaff, []string{"orders", "customers", "settings"})
	for _, expected := range []Permission{SalesRead, SalesWrite, SupportRead, BusinessSettings} {
		if !contains(permissions, expected) {
			t.Fatalf("legacy mapping missing %s", expected)
		}
	}
	if _, err := NormalizeExtras([]string{"orders"}); err == nil {
		t.Fatal("deprecated permission names must not be accepted for new grants")
	}
}

func TestEffectiveAppliesRevocations(t *testing.T) {
	permissions := Effective(models.BusinessRoleFinance, []string{"!sales:read"})
	if contains(permissions, SalesRead) {
		t.Fatal("a revoked role default must not be granted")
	}
	if !contains(permissions, FinanceRead) {
		t.Fatal("role defaults that were not revoked must stay granted")
	}
}

func TestNormalizeExtrasValidatesRevocations(t *testing.T) {
	normalized, err := NormalizeExtras([]string{"!sales:read", "catalogue:read"})
	if err != nil {
		t.Fatalf("revocations must be accepted: %v", err)
	}
	if len(normalized) != 2 {
		t.Fatalf("expected a grant and a revocation, got %v", normalized)
	}
	if _, err := NormalizeExtras([]string{"!not-a-permission"}); err == nil {
		t.Fatal("an unknown revoked permission must be rejected")
	}
	if _, err := NormalizeExtras([]string{"sales:read", "!sales:read"}); err == nil {
		t.Fatal("granting and revoking the same permission must be rejected")
	}
}

func TestOnlyOwnerCanAssignAdmin(t *testing.T) {
	if CanAssignRole(models.BusinessRoleAdmin, models.BusinessRoleAdmin) {
		t.Fatal("an admin must not create another admin")
	}
	if !CanAssignRole(models.BusinessRoleOwner, models.BusinessRoleAdmin) {
		t.Fatal("the owner must be able to create an admin")
	}
	if CanAssignRole(models.BusinessRoleAdmin, models.BusinessRoleOwner) {
		t.Fatal("owner must never be assignable")
	}
	if !CanAssignRole(models.BusinessRoleManager, models.BusinessRoleStaff) {
		t.Fatal("a manager must be able to assign staff")
	}
	if CanAssignRole(models.BusinessRoleStaff, models.BusinessRoleManager) {
		t.Fatal("a staff member must not assign a manager")
	}
}

func TestAssignableRolesRespectRank(t *testing.T) {
	admin := AssignableRoles(models.BusinessRoleAdmin)
	if containsRole(admin, models.BusinessRoleAdmin) || containsRole(admin, models.BusinessRoleOwner) {
		t.Fatal("admin must not be able to grant admin or owner")
	}
	if !containsRole(admin, models.BusinessRoleManager) {
		t.Fatal("admin should be able to grant manager")
	}
}

func TestWorkspaceAccessHas(t *testing.T) {
	workspace := WorkspaceAccess{Permissions: []string{string(StaffRead)}}
	if !workspace.Has(StaffRead) {
		t.Fatal("granted permission was not found")
	}
	if workspace.Has(BillingManage) {
		t.Fatal("ungranted permission was reported as granted")
	}
}

func contains(permissions []Permission, wanted Permission) bool {
	for _, permission := range permissions {
		if permission == wanted {
			return true
		}
	}
	return false
}

func containsRole(roles []models.BusinessRole, wanted models.BusinessRole) bool {
	for _, role := range roles {
		if role == wanted {
			return true
		}
	}
	return false
}
