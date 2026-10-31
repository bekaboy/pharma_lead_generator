package requests

import "github.com/NdoleStudio/httpsms/pkg/services"

// BulkCSVUpdate is the full-document payload for a saved CSV file.
type BulkCSVUpdate struct {
	Name           string                     `json:"name"`
	DefaultSender  string                     `json:"default_sender"`
	DefaultContent string                     `json:"default_content"`
	Revision       uint                       `json:"revision"`
	Rows           []services.BulkCSVRowInput `json:"rows"`
}

// BulkCSVSend is the payload for a server-side batch send.
type BulkCSVSend struct {
	Revision uint `json:"revision"`
}

// BulkOptOut is a manual suppression request.
type BulkOptOut struct {
	PhoneNumber string `json:"phone_number"`
	Reason      string `json:"reason"`
	Source      string `json:"source"`
}

// BulkCSVApplyContent is the payload for applying shared content to several files.
type BulkCSVApplyContent struct {
	Content        string                             `json:"content"`
	ClearOverrides bool                               `json:"clear_overrides"`
	Files          []services.BulkCSVApplyContentFile `json:"files"`
}

// BulkCSVAddRow is the payload for adding one recipient to a file.
type BulkCSVAddRow struct {
	PhoneNumber string `json:"phone_number"`
	Sender      string `json:"sender"`
	Revision    uint   `json:"revision"`
}

// BulkCSVContactCheck is a list of phone numbers to look up.
type BulkCSVContactCheck struct {
	PhoneNumbers []string `json:"phone_numbers"`
}

// BulkCSVAddRows appends several recipients to a saved file.
type BulkCSVAddRows struct {
	PhoneNumbers []string `json:"phone_numbers"`
	Revision     uint     `json:"revision"`
	MaxRows      int      `json:"max_rows"`
}
