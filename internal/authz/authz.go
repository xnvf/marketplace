package authz

import (
	"fmt"
	"strings"
	"sync"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
)

const casbinModel = `
[request_definition]
r = sub, obj, act

[policy_definition]
p = sub, obj, act, eft

[role_definition]
g = _, _

[policy_effect]
e = some(where (p.eft == allow)) && !some(where (p.eft == deny))

[matchers]
m = g(r.sub, p.sub) && keyMatch(r.obj, p.obj) && regexMatch(r.act, p.act)
`

// Enforcer wraps casbin.Enforcer for cqyd authorization.
type Enforcer struct {
	mu    sync.RWMutex
	inner *casbin.Enforcer
}

// NewEnforcer creates a Casbin enforcer with the cqyd RBAC model.
func NewEnforcer() (*Enforcer, error) {
	m, err := model.NewModelFromString(casbinModel)
	if err != nil {
		return nil, fmt.Errorf("casbin model: %w", err)
	}
	e, err := casbin.NewEnforcer(m)
	if err != nil {
		return nil, fmt.Errorf("casbin enforcer: %w", err)
	}
	return &Enforcer{inner: e}, nil
}

// Enforce checks whether a subject has permission to perform action on object.
func (e *Enforcer) Enforce(sub, obj, act string) (bool, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.inner.Enforce(sub, obj, act)
}

// AddPolicy adds a policy rule: p, sub, obj, act, eft.
func (e *Enforcer) AddPolicy(params ...string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	vals := make([]interface{}, len(params))
	for i, p := range params {
		vals[i] = p
	}
	return e.inner.AddPolicy(vals...)
}

// RemovePolicy removes a policy rule.
func (e *Enforcer) RemovePolicy(params ...string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	vals := make([]interface{}, len(params))
	for i, p := range params {
		vals[i] = p
	}
	return e.inner.RemovePolicy(vals...)
}

// AddRoleBinding adds a grouping policy: g, user, role.
func (e *Enforcer) AddRoleBinding(user, role string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.inner.AddGroupingPolicy(user, role)
}

// RemoveRoleBinding removes a grouping policy.
func (e *Enforcer) RemoveRoleBinding(user, role string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.inner.RemoveGroupingPolicy(user, role)
}

// GetRolesForUser returns all roles assigned to a user.
func (e *Enforcer) GetRolesForUser(user string) ([]string, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.inner.GetRolesForUser(user)
}

// GetPolicies returns all current policies.
func (e *Enforcer) GetPolicies() ([][]string, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.inner.GetPolicy()
}

// GetRoleBindings returns all current role bindings.
func (e *Enforcer) GetRoleBindings() ([][]string, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.inner.GetGroupingPolicy()
}

// SeedBasePolicies seeds the initial roles and policies for the cqyd platform.
// This is called once at startup and is idempotent.
func (e *Enforcer) SeedBasePolicies() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	basePolicies := [][]string{
		// super_admin: full access to all resources
		{"super_admin", "resource:*", "(read|write|delete|execute|manage)", "allow"},

		// pool_admin: full access to pools and nodes in their scope
		{"pool_admin", "resource:pool/*", "(read|write|delete|execute|manage)", "allow"},
		{"pool_admin", "resource:node/*", "(read|write|delete|execute)", "allow"},

		// pool_viewer: read-only access to pools and nodes
		{"pool_viewer", "resource:pool/*", "(read)", "allow"},
		{"pool_viewer", "resource:node/*", "(read)", "allow"},

		// auditor: read-only access to everything but can also read audit logs
		{"auditor", "resource:*", "(read)", "allow"},
		{"auditor", "resource:audit_log", "(read)", "allow"},
	}

	for _, p := range basePolicies {
		vals := make([]interface{}, len(p))
		for i, v := range p {
			vals[i] = v
		}
		has, _ := e.inner.HasPolicy(vals...)
		if !has {
			if _, err := e.inner.AddPolicy(vals...); err != nil {
				return fmt.Errorf("seed policy %v: %w", p, err)
			}
		}
	}

	return nil
}

// SubjectFromSession extracts the subject string from a username.
// In later stages this will include scope context (pool ID, project ID).
func SubjectFromSession(username string) string {
	if strings.TrimSpace(username) == "" {
		return ""
	}
	return fmt.Sprintf("user:%s", username)
}
