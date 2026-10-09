package templates

import (
	"fmt"
	"strings"

	"github.com/aymerick/raymond"
)

type Renderer struct {
	templates map[string]*raymond.Template
}

func NewRenderer() *Renderer {
	return &Renderer{
		templates: make(map[string]*raymond.Template),
	}
}

func (r *Renderer) LoadTemplate(name, content string) error {
	tmpl, err := raymond.Parse(content)
	if err != nil {
		return fmt.Errorf("parse template %s: %w", name, err)
	}
	r.templates[name] = tmpl
	return nil
}

func (r *Renderer) Render(name string, data any) (string, error) {
	tmpl, ok := r.templates[name]
	if !ok {
		return "", fmt.Errorf("template not found: %s", name)
	}

	result, err := tmpl.Exec(data)
	if err != nil {
		return "", fmt.Errorf("execute template %s: %w", name, err)
	}

	return strings.TrimSpace(result), nil
}

// ===================== Data Structures for Templates =====================

type TemplateData struct {
	CompanyName string            `json:"company_name"`
	Phone       string            `json:"phone"`
	Medicines   []MedicineData    `json:"medicines"`
	Custom      map[string]string `json:"custom,omitempty"`
}

type MedicineData struct {
	Name     string  `json:"name"`
	Category string  `json:"category"`
	Price    float64 `json:"price"`
	Unit     string  `json:"unit"`
	Stock    int     `json:"stock"`
}

// ===================== Built-in Templates =====================

var BuiltinTemplates = map[string]string{
	"promo_standard": `{{company_name}} PROMO
{{#each medicines}}
{{name}} - {{price}} ETB
{{/each}}
Contact: {{phone}}`,

	"flash_sale": `⚡ FLASH SALE - {{company_name}}
{{#each medicines}}
{{name}}: {{price}} ETB (was {{old_price}})
{{/each}}
Limited stock! Call {{phone}}`,

	"new_stock": `📦 NEW STOCK - {{company_name}}
{{#each medicines}}
{{name}} - {{price}} ETB
{{/each}}
Available now. Contact {{phone}}`,

	"custom": `{{custom.header}}
{{#each medicines}}
{{name}} - {{price}} {{unit}}
{{/each}}
{{custom.footer}}`,
}

// ===================== Helpers =====================

func init() {
	raymond.RegisterHelper("formatPrice", func(price float64) string {
		return fmt.Sprintf("%.2f", price)
	})

	raymond.RegisterHelper("eq", func(a, b any) bool {
		return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
	})

	raymond.RegisterHelper("neq", func(a, b any) bool {
		return fmt.Sprintf("%v", a) != fmt.Sprintf("%v", b)
	})

	raymond.RegisterHelper("gt", func(a, b float64) bool {
		return a > b
	})

	raymond.RegisterHelper("lt", func(a, b float64) bool {
		return a < b
	})
}

func (r *Renderer) LoadBuiltins() error {
	for name, content := range BuiltinTemplates {
		if err := r.LoadTemplate(name, content); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) PreviewTemplate(name string, data TemplateData) (string, error) {
	return r.Render(name, data)
}

// ===================== SMS Content Builder =====================

func BuildSMSContent(companyName, phone string, medicines []MedicineData, templateName string, custom map[string]string) (string, error) {
	r := NewRenderer()
	if err := r.LoadBuiltins(); err != nil {
		return "", err
	}

	data := TemplateData{
		CompanyName: companyName,
		Phone:       phone,
		Medicines:   medicines,
		Custom:      custom,
	}

	return r.Render(templateName, data)
}

// RenderContent renders a template body stored in the database, falling back to
// nothing when the content cannot be parsed. Promoter-authored templates must be
// honoured, not just the built-ins.
func RenderContent(name, content string, data any) (string, error) {
	if strings.TrimSpace(content) == "" {
		return "", fmt.Errorf("template %s has no content", name)
	}
	tmpl, err := raymond.Parse(content)
	if err != nil {
		return "", fmt.Errorf("parse template %s: %w", name, err)
	}
	result, err := tmpl.Exec(data)
	if err != nil {
		return "", fmt.Errorf("execute template %s: %w", name, err)
	}
	return strings.TrimSpace(result), nil
}

// HasBuiltin reports whether a built-in template with this name exists.
func HasBuiltin(name string) bool {
	_, ok := BuiltinTemplates[name]
	return ok
}
