package authentication

import (
	"context"
	"slices"
	"strings"

	"github.com/govengers/auth"
)

const realmRolesPath = "realm_access.roles"

// requireRole is the OIDC OnLogin hook that refuses a user without role with 403; no role admits every
// user of the identity provider. The realm and the client's role paths read the roles the provider
// collected from the access and ID token; any other path walks the ID token claims.
func requireRole(role, rolePath, clientID string) auth.Hook {
	if role == "" {
		return nil
	}
	return func(_ context.Context, identity *auth.Identity) (*auth.Identity, error) {
		if !hasRole(identity, rolePath, clientID, role) {
			return nil, &auth.Error{Kind: auth.ErrForbidden, Reason: "missing role " + role + " at " + rolePath}
		}
		return identity, nil
	}
}

func hasRole(identity *auth.Identity, rolePath, clientID, role string) bool {
	switch rolePath {
	case realmRolesPath:
		return slices.Contains(identity.OIDCRoles, role)
	case "resource_access." + clientID + ".roles":
		return slices.Contains(identity.OIDCClientRoles, role)
	default:
		return claimsContain(identity.Claims, rolePath, role)
	}
}

// claimsContain follows the dot-separated path through nested claims and reports whether it ends in an
// array holding role.
func claimsContain(claims map[string]any, path, role string) bool {
	var current any = claims
	for part := range strings.SplitSeq(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return false
		}
		if current, ok = object[part]; !ok {
			return false
		}
	}
	roles, ok := current.([]any)
	return ok && slices.Contains(roles, any(role))
}
