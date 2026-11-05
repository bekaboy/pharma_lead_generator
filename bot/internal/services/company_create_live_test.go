package services

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The organisation builder used to insert into companies without workspace_id,
// which is NOT NULL. The operator saw SQLSTATE 23502 naming a column rather
// than the actual problem. These checks run against the live database because
// the constraint and the FK are the authority.

func TestCreateCompanyForAdminRejectsEmptyWorkspace(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	name := fmt.Sprintf("Tenantless-%d", time.Now().UnixNano())

	_, err := c.CreateCompanyForAdmin(ctx, "   ", name, 0)
	if err == nil {
		t.Fatal("creating an organisation without a workspace must fail")
	}
	if !strings.Contains(err.Error(), "no workspace") {
		t.Fatalf("the error should name the missing tenant, got: %v", err)
	}

	var count int
	if err := c.Pool().QueryRow(ctx,
		`SELECT count(*) FROM companies WHERE name = $1`, name).Scan(&count); err != nil {
		t.Fatalf("count inserted rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("a rejected create inserted %d row(s)", count)
	}
}

func TestCreateCompanyForAdminIsWorkspaceScoped(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()

	spaces, err := c.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("list workspaces: %v", err)
	}
	if len(spaces) < 2 {
		t.Skip("needs two workspaces to prove the duplicate check is per-tenant")
	}
	wsA, wsB := spaces[0].ID, spaces[1].ID
	name := fmt.Sprintf("Tenancy-%d", time.Now().UnixNano())

	compA, err := c.CreateCompanyForAdmin(ctx, wsA, name, 0)
	if err != nil {
		t.Fatalf("create in workspace A: %v", err)
	}
	t.Cleanup(func() { deleteLiveCompany(t, c, compA.ID) })

	// Two admins may legitimately work with a distributor that shares a name.
	// idx_companies_workspace_name allows it, so the application must too.
	compB, err := c.CreateCompanyForAdmin(ctx, wsB, name, 0)
	if err != nil {
		t.Fatalf("the same name must be allowed in another workspace, got: %v", err)
	}
	t.Cleanup(func() { deleteLiveCompany(t, c, compB.ID) })

	assertCompanyWorkspace(t, c, compA.ID, wsA)
	assertCompanyWorkspace(t, c, compB.ID, wsB)

	// The duplicate check still applies inside one workspace.
	if _, err := c.CreateCompanyForAdmin(ctx, wsA, name, 0); err == nil {
		t.Fatal("a duplicate name in the same workspace must be refused")
	}
}

func TestCreateCompanyForAdminRejectsUnknownWorkspace(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	name := fmt.Sprintf("Orphan-%d", time.Now().UnixNano())

	// A valid UUID that is not a workspace. companies_workspace_fk must reject
	// the insert, so no organisation can exist outside a tenant.
	const unknown = "00000000-0000-4000-8000-000000000000"
	_, err := c.CreateCompanyForAdmin(ctx, unknown, name, 0)
	if err == nil {
		t.Fatal("creating an organisation in an unknown workspace must fail")
	}
	if strings.Contains(err.Error(), "no workspace") {
		t.Fatalf("a workspace was supplied, so the FK should reject it, got: %v", err)
	}
}

func assertCompanyWorkspace(t *testing.T, c *SupabaseClient, companyID, want string) {
	t.Helper()
	var got string
	if err := c.Pool().QueryRow(context.Background(),
		`SELECT workspace_id::text FROM companies WHERE id = $1`, companyID).Scan(&got); err != nil {
		t.Fatalf("read workspace of %s: %v", companyID, err)
	}
	if got != want {
		t.Fatalf("company %s belongs to %s, want %s", companyID, got, want)
	}
}

func deleteLiveCompany(t *testing.T, c *SupabaseClient, companyID string) {
	t.Helper()
	if _, err := c.Pool().Exec(context.Background(),
		`DELETE FROM companies WHERE id = $1`, companyID); err != nil {
		t.Errorf("cleanup company %s: %v", companyID, err)
	}
}
