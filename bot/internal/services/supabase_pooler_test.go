package services

import "testing"

// Supabase's transaction pooler multiplexes connections, so a named prepared
// statement from one request can outlive the backend slot it was prepared on.
// pgx caches statements under generated names and the collision surfaces as
// SQLSTATE 42P05, which failed the migration runner at boot. The fix is only
// safe to apply to pooler DSNs: a direct connection benefits from the cache.
func TestUsesTransactionPooler(t *testing.T) {
	tests := []struct {
		name string
		dsn  string
		want bool
	}{
		{
			name: "supabase transaction pooler",
			dsn:  "postgresql://postgres.abc:pw@aws-0-eu-central-1.pooler.supabase.com:6543/postgres",
			want: true,
		},
		{
			name: "supabase session pooler",
			dsn:  "postgresql://postgres.abc:pw@aws-0-eu-central-1.pooler.supabase.com:5432/postgres",
			want: true,
		},
		{
			name: "bare pgbouncer transaction port",
			dsn:  "postgresql://user:pw@db.internal:6432/postgres",
			want: true,
		},
		{
			// The caching must survive a direct connection, or the fix trades
			// a crash for a silent throughput loss.
			name: "direct supabase connection",
			dsn:  "postgresql://postgres:pw@db.abc.supabase.co:5432/postgres",
			want: false,
		},
		{
			name: "local socket",
			dsn:  "postgresql://user:pw@localhost:5432/httpsms",
			want: false,
		},
		{
			name: "garbage dsn is not a pooler",
			dsn:  "://nonsense",
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := usesTransactionPooler(tc.dsn); got != tc.want {
				t.Fatalf("usesTransactionPooler(%q) = %v, want %v", tc.dsn, got, tc.want)
			}
		})
	}
}
