package services

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func liveClient(t *testing.T) *SupabaseClient {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live check")
	}
	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

// liveWorkspaceID is the tenant every live fixture belongs to. Tests that
// exercise workspace-scoped queries must pass it explicitly, which also proves
// the query is not silently falling back to a global scan.
func liveWorkspaceID(t *testing.T, c *SupabaseClient) string {
	t.Helper()
	id, err := c.DefaultWorkspaceID(context.Background())
	if err != nil {
		t.Fatalf("default workspace: %v", err)
	}
	return id
}

func createLiveCompany(t *testing.T, c *SupabaseClient, prefix string) string {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	var id string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO companies (name, status, workspace_id) VALUES ($1, 'active', $2) RETURNING id
	`, name, liveWorkspaceID(t, c)).Scan(&id); err != nil {
		t.Fatalf("create company %s: %v", prefix, err)
	}
	t.Cleanup(func() {
		_, _ = c.Pool().Exec(context.Background(), `DELETE FROM companies WHERE id = $1`, id)
	})
	return id
}
