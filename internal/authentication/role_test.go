package authentication

import (
	"errors"
	"testing"

	"github.com/govengers/auth"
)

func TestRequireRole(t *testing.T) {
	identity := &auth.Identity{
		Provider:        oidcName,
		Subject:         "operator",
		Active:          true,
		OIDCRoles:       []string{"offline_access", "cryo-admin"},
		OIDCClientRoles: []string{"viewer"},
		Claims: map[string]any{
			"realm_access":    map[string]any{"roles": []any{"offline_access", "cryo-admin"}},
			"resource_access": map[string]any{"other": map[string]any{"roles": []any{"operator"}}},
			"cryo":            map[string]any{"roles": []any{"backup"}, "level": "high"},
		},
	}
	testCases := []struct {
		name     string
		role     string
		rolePath string
		allowed  bool
	}{
		{name: "no role admits everyone", role: "", rolePath: realmRolesPath, allowed: true},
		{name: "realm role present", role: "cryo-admin", rolePath: realmRolesPath, allowed: true},
		{name: "realm role absent", role: "missing", rolePath: realmRolesPath},
		{name: "client role present", role: "viewer", rolePath: "resource_access.cryo.roles", allowed: true},
		{name: "client role absent", role: "admin", rolePath: "resource_access.cryo.roles"},
		{name: "another client's roles from the claims", role: "operator", rolePath: "resource_access.other.roles", allowed: true},
		{name: "custom claims path present", role: "backup", rolePath: "cryo.roles", allowed: true},
		{name: "custom claims path absent", role: "restore", rolePath: "cryo.roles"},
		{name: "path ends in a string", role: "high", rolePath: "cryo.level"},
		{name: "path ends in an object", role: "cryo-admin", rolePath: "realm_access"},
		{name: "missing intermediate claim", role: "x", rolePath: "cryo.groups.roles"},
		{name: "unknown top-level claim", role: "x", rolePath: "nope.roles"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			hook := requireRole(testCase.role, testCase.rolePath, "cryo")
			if hook == nil {
				if !testCase.allowed {
					t.Fatal("no hook, so everyone is admitted")
				}
				return
			}
			admitted, err := hook(t.Context(), identity)
			switch {
			case testCase.allowed && (err != nil || admitted != identity):
				t.Fatalf("refused: %v", err)
			case !testCase.allowed && !errors.Is(err, auth.ErrForbidden):
				t.Fatalf("error = %v, want ErrForbidden", err)
			}
		})
	}
}

func TestRequireRoleWithoutClaims(t *testing.T) {
	hook := requireRole("cryo-admin", "cryo.roles", "cryo")
	if _, err := hook(t.Context(), &auth.Identity{Provider: oidcName, Subject: "operator", Active: true}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("an identity without claims: %v, want ErrForbidden", err)
	}
}
