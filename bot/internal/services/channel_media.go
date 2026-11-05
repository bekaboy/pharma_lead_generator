package services

import "context"

// TelegramProductImageKey returns the R2 object key of a product image, or ""
// when none is on file.
//
// It returns the key rather than a URL because only the R2 client can turn a
// key into a public URL, and the caller is the one that holds the client.
func (c *SupabaseClient) TelegramProductImageKey(ctx context.Context, companyID string, medicineIDs []string) (string, error) {
	if len(medicineIDs) == 0 {
		return "", nil
	}

	var objectKey *string
	err := c.pool.QueryRow(ctx, `
		SELECT md.object_key
		  FROM medicines m
		  JOIN media md ON md.id = m.image_media_id
		 WHERE m.id = ANY($1::uuid[])
		   AND ($2 = '' OR m.company_id::text = $2)
		 ORDER BY md.created_at
		 LIMIT 1
	`, medicineIDs, companyID).Scan(&objectKey)
	if err != nil {
		return "", nil
	}
	if objectKey == nil {
		return "", nil
	}
	return *objectKey, nil
}
