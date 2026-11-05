package services

import (
	"context"
	"os"
	"strings"
	"testing"
)

// GetCompanyForChat used to send a literal "%s" to Postgres. pgx only
// understands $N placeholders, so the statement failed to parse and every
// caller got an error where "no rows" was the correct answer. Nothing caught it
// because the query string looked plausible in the source.
//
// The guard is a live parse, because that is the only thing that reliably
// catches a malformed statement.
func TestGetCompanyForChatQueryIsValid(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set; set it to run the live query check")
	}
	ctx := context.Background()
	c, err := NewSupabaseClient(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer c.Close()

	// A chat id that cannot be bound to anything. The correct answer is
	// (nil, "", nil); a broken statement returns an error instead.
	comp, status, err := c.GetCompanyForChat(ctx, 933955823)
	if err != nil {
		t.Fatalf("GetCompanyForChat returned an error for an unbound chat: %v", err)
	}
	if comp != nil {
		t.Errorf("expected no company for an unbound chat, got %+v", comp)
	}
	if status != "" {
		t.Errorf("expected empty status, got %q", status)
	}
}

// Every query in this file is checked for Go-style format verbs, which pgx
// would pass through to Postgres verbatim.
func TestNoQueriesContainGoFormatVerbs(t *testing.T) {
	forbidden := []string{"%s", "%d", "%v", "%q"}

	files := []string{"orgs.go", "company_profile.go", "supabase.go", "product_crud.go"}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(data)

		// Walk each backtick-quoted block and check it only when it looks like
		// SQL, so log and message format strings are ignored.
		for _, block := range backtickBlocks(src) {
			upper := strings.ToUpper(block)
			if !strings.Contains(upper, "SELECT") && !strings.Contains(upper, "INSERT") &&
				!strings.Contains(upper, "UPDATE") && !strings.Contains(upper, "DELETE") {
				continue
			}
			for _, verb := range forbidden {
				if strings.Contains(block, verb) {
					t.Errorf("%s: a query contains %q, which pgx does not substitute:\n%s",
						name, verb, firstLine(block))
				}
			}
		}
	}
}

func backtickBlocks(s string) []string {
	var out []string
	parts := strings.Split(s, "`")
	for i := 0; i+1 < len(parts); i += 2 {
		out = append(out, parts[i+1])
	}
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

func TestCompanyQueryRejectsConflictingLicenceFilters(t *testing.T) {
	c := &SupabaseClient{}
	_, err := c.FindCompanies(context.Background(), CompanyQuery{
		WorkspaceID:    "00000000-0000-0000-0000-000000000000",
		HasLicense:     true,
		MissingLicense: true,
	})
	if err == nil {
		t.Fatal("expected conflicting licence filters to be rejected")
	}
}
