package services

import (
	"context"
	"strings"
	"time"
)

// Lead is one recent customer event worth acting on.
type Lead struct {
	EventType   string
	CompanyName string
	BuyerName   string
	Phone       string
	CreatedAt   time.Time
}

// RecentLeads returns the latest quotes, callbacks, interests, replies and
// opt-outs for one workspace.
func (c *SupabaseClient) RecentLeads(ctx context.Context, workspaceID string, limit int) ([]Lead, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := c.pool.Query(ctx, `
		SELECT ce.event_type, co.name, COALESCE(NULLIF(b.name, ''), ''),
		       COALESCE(NULLIF(ce.phone, ''), NULLIF(b.phone_number, ''), ''),
		       ce.created_at
		  FROM customer_events ce
		  JOIN companies co ON co.id = ce.company_id
		  LEFT JOIN buyers b ON b.id = ce.buyer_id
		 WHERE co.workspace_id = $1
		   AND ce.event_type IN ($2,$3,$4,$5,$6)
		 ORDER BY ce.created_at DESC
		 LIMIT $7
	`, workspaceID, EventQuoteRequested, EventCallbackRequested, EventInterest,
		EventReplyReceived, EventConsentWithdrawn, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Lead{}
	for rows.Next() {
		var l Lead
		if err := rows.Scan(&l.EventType, &l.CompanyName, &l.BuyerName,
			&l.Phone, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
