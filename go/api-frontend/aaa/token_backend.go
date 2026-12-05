package aaa

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
)

type TokenBackend interface {
	AdminActionsForToken(ctx context.Context, token string) map[string]bool
	TokenInfoForToken(token string) (*TokenInfo, time.Time)
	StoreTokenInfo(token string, ti *TokenInfo) error
	TokenIsValid(token string) bool
	TouchTokenInfo(token string)
	Type() string
}

const tokenPrefix = "api-frontend-session:"

func tokenKey(tb TokenBackend, token string) string {
	return tokenPrefix + fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
}

func AdminActionsForToken(ctx context.Context, tb TokenBackend, token string) map[string]bool {
	if ti, _ := tb.TokenInfoForToken(token); ti != nil {
		return ti.AdminActions(ctx)
	}

	return make(map[string]bool)
}

type TokenInfo struct {
	AdminRoles map[string]bool `json:"admin_roles" redis:"admin_roles"`
	Username   string          `json:"username" redis:"username"`
	CreatedAt  time.Time       `json:"created_at" redis:"created_at"`
}

func (ti *TokenInfo) AdminActions(ctx context.Context) map[string]bool {
	roles := make([]string, 0, len(ti.AdminRoles))
	for role := range ti.AdminRoles {
		roles = append(roles, role)
	}
	return ActionsForRoles(ctx, roles)
}

// the role that holds every action
const allAdminRole = "ALL"

// the actions of the admin UI plugins, see SetPluginActions
var pluginActions atomic.Pointer[func(context.Context) []string]

// SetPluginActions sets the source of the actions the admin UI plugins name
// that are not core actions (go/plugin/caddy2/api). An admin with the role
// ALL holds them on top of the core actions, as it holds every core action.
// It is called for each request of such an admin: it must not block.
func SetPluginActions(list func(context.Context) []string) {
	pluginActions.Store(&list)
}

// the union of the actions of each role in conf/adminroles.conf and of the
// built-in roles (pfconfig config::AdminRoles)
func roleActions(ctx context.Context, roles []string) map[string]bool {
	actions := make(map[string]bool)
	adminRoles := pfconfigdriver.GetStruct(ctx, "AdminRoles").(*pfconfigdriver.AdminRoles)

	for _, role := range roles {
		for action := range adminRoles.Element[role].Actions {
			actions[action] = true
		}
	}

	return actions
}

// CoreActions are the admin role actions of core
// (pf::constants::admin_roles), the actions of the role ALL
func CoreActions(ctx context.Context) map[string]bool {
	return roleActions(ctx, []string{allAdminRole})
}

// ActionsForRoles are the actions of admin roles (conf/adminroles.conf), the
// union of the actions of each role. An unknown role has no action. The role
// ALL also holds the actions of the admin UI plugins (SetPluginActions);
// ALL_PF_ONLY does not.
func ActionsForRoles(ctx context.Context, roles []string) map[string]bool {
	actions := roleActions(ctx, roles)
	if list := pluginActions.Load(); list != nil && slices.Contains(roles, allAdminRole) {
		for _, action := range (*list)(ctx) {
			actions[action] = true
		}
	}
	return actions
}

func ValidTokenExpiration(ti *TokenInfo, expiration time.Time, max time.Duration) (*TokenInfo, time.Time) {
	if time.Now().Sub(ti.CreatedAt) > max {
		// Token has reached max expiration
		return nil, time.Unix(0, 0)
	}

	if expiration.After(ti.CreatedAt.Add(max)) {
		expiration = ti.CreatedAt.Add(max)
	}

	return ti, expiration
}
