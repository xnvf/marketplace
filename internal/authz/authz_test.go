package authz

import (
	"testing"
)

func TestNewEnforcer(t *testing.T) {
	e, err := NewEnforcer()
	if err != nil {
		t.Fatalf("NewEnforcer: %v", err)
	}
	if e == nil {
		t.Fatal("enforcer is nil")
	}
}

func TestSeedBasePolicies(t *testing.T) {
	e, _ := NewEnforcer()
	if err := e.SeedBasePolicies(); err != nil {
		t.Fatalf("SeedBasePolicies: %v", err)
	}
	policies, err := e.GetPolicies()
	if err != nil {
		t.Fatalf("GetPolicies: %v", err)
	}
	if len(policies) < 6 {
		t.Fatalf("expected at least 6 base policies, got %d", len(policies))
	}
}

func TestEnforceSuperAdmin(t *testing.T) {
	e, _ := NewEnforcer()
	e.SeedBasePolicies()
	e.AddRoleBinding("user:admin", "super_admin")

	tests := []struct {
		obj, act string
		want     bool
	}{
		{"resource:pool/pool-1", "write", true},
		{"resource:node/node-1", "delete", true},
		{"resource:audit_log", "read", true},
		{"resource:anything", "execute", true},
	}
	for _, tt := range tests {
		ok, err := e.Enforce("user:admin", tt.obj, tt.act)
		if err != nil {
			t.Errorf("Enforce(%q,%q): %v", tt.obj, tt.act, err)
		}
		if ok != tt.want {
			t.Errorf("Enforce(%q,%q) = %v, want %v", tt.obj, tt.act, ok, tt.want)
		}
	}
}

func TestEnforcePoolAdmin(t *testing.T) {
	e, _ := NewEnforcer()
	e.SeedBasePolicies()
	e.AddRoleBinding("user:pooladm", "pool_admin")

	allowed := []struct{ obj, act string }{
		{"resource:pool/pool-gz", "write"},
		{"resource:pool/pool-gz", "read"},
		{"resource:node/node-abc", "execute"},
	}
	denied := []struct{ obj, act string }{
		{"resource:audit_log", "read"},
		{"resource:user", "write"},
	}
	for _, c := range allowed {
		ok, _ := e.Enforce("user:pooladm", c.obj, c.act)
		if !ok {
			t.Errorf("pool_admin should be allowed: %s %s", c.obj, c.act)
		}
	}
	for _, c := range denied {
		ok, _ := e.Enforce("user:pooladm", c.obj, c.act)
		if ok {
			t.Errorf("pool_admin should be denied: %s %s", c.obj, c.act)
		}
	}
}

func TestEnforceAuditor(t *testing.T) {
	e, _ := NewEnforcer()
	e.SeedBasePolicies()
	e.AddRoleBinding("user:auditor", "auditor")

	ok, _ := e.Enforce("user:auditor", "resource:audit_log", "read")
	if !ok {
		t.Error("auditor should read audit_log")
	}
	ok, _ = e.Enforce("user:auditor", "resource:pool/pool-1", "write")
	if ok {
		t.Error("auditor should not write pools")
	}
}

func TestEnforceViewer(t *testing.T) {
	e, _ := NewEnforcer()
	e.SeedBasePolicies()
	e.AddRoleBinding("user:viewer", "pool_viewer")

	ok, _ := e.Enforce("user:viewer", "resource:pool/pool-1", "read")
	if !ok {
		t.Error("viewer should read pools")
	}
	ok, _ = e.Enforce("user:viewer", "resource:pool/pool-1", "delete")
	if ok {
		t.Error("viewer should not delete pools")
	}
}

func TestSubjectFromSession(t *testing.T) {
	cases := map[string]string{
		"admin":  "user:admin",
		"":       "",
		"  \t  ": "",
	}
	for in, want := range cases {
		got := SubjectFromSession(in)
		if got != want {
			t.Errorf("SubjectFromSession(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIdempotentSeed(t *testing.T) {
	e, _ := NewEnforcer()
	e.SeedBasePolicies()
	p1, _ := e.GetPolicies()
	e.SeedBasePolicies()
	p2, _ := e.GetPolicies()
	if len(p1) != len(p2) {
		t.Errorf("seed should be idempotent: %d vs %d policies", len(p1), len(p2))
	}
}

func TestAddRemovePolicy(t *testing.T) {
	e, _ := NewEnforcer()
	added, err := e.AddPolicy("custom_role", "resource:custom", "read", "allow")
	if err != nil {
		t.Fatalf("AddPolicy: %v", err)
	}
	if !added {
		t.Fatal("expected policy to be added")
	}
	removed, err := e.RemovePolicy("custom_role", "resource:custom", "read", "allow")
	if err != nil {
		t.Fatalf("RemovePolicy: %v", err)
	}
	if !removed {
		t.Fatal("expected policy to be removed")
	}
}

func TestAddRemoveRoleBinding(t *testing.T) {
	e, _ := NewEnforcer()
	e.SeedBasePolicies()
	added, err := e.AddRoleBinding("user:testuser", "pool_viewer")
	if err != nil {
		t.Fatalf("AddRoleBinding: %v", err)
	}
	if !added {
		t.Fatal("expected binding to be added")
	}
	roles, _ := e.GetRolesForUser("user:testuser")
	found := false
	for _, r := range roles {
		if r == "pool_viewer" {
			found = true
		}
	}
	if !found {
		t.Errorf("user:testuser should have pool_viewer role, got %v", roles)
	}
	removed, _ := e.RemoveRoleBinding("user:testuser", "pool_viewer")
	if !removed {
		t.Fatal("expected binding to be removed")
	}
}
