package usecases

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	qontak "github.com/gsoultan/qontak-sdk"

	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
)

// Bounds on a template, from Meta's rules.
const (
	maxTemplateName   = 512
	maxTemplateBody   = 1024
	maxTemplateHeader = 60
	maxTemplateFooter = 60
	maxTemplateValue  = 200
)

var templateName = regexp.MustCompile(`^[a-z0-9_]+$`)

// templateCategories are the categories Meta takes.
var templateCategories = []string{"MARKETING", "UTILITY", "AUTHENTICATION"}

// Templates copies a provider's templates from its API and submits new ones.
type Templates struct {
	repo    repositories.Repository
	gateway *Gateway
	now     func() time.Time
}

// NewTemplates builds the usecase.
func NewTemplates(repo repositories.Repository, gateway *Gateway) *Templates {
	return &Templates{repo: repo, gateway: gateway, now: time.Now}
}

// List reads the templates last copied from the provider's API.
func (u *Templates) List(ctx context.Context, tenantID, providerID string) ([]*entities.Template, error) {
	p, err := u.repo.GetProvider(ctx, tenantID, providerID, false)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrProviderNotFound
	}
	return u.repo.ListTemplates(ctx, tenantID, providerID)
}

// Sync copies the account's templates from its API again.
func (u *Templates) Sync(ctx context.Context, tenantID, providerID string) ([]*entities.Template, error) {
	p, err := u.repo.GetProvider(ctx, tenantID, providerID, true)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrProviderNotFound
	}
	d, err := u.gateway.Driver(p)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	list, err := d.Templates(cctx)
	if err != nil {
		return nil, providerError(p.Kind, err)
	}
	now := u.now().UTC()
	out := make([]*entities.Template, 0, len(list))
	for _, t := range list {
		if t.ID == "" {
			continue
		}
		out = append(out, templateOf(t, tenantID, providerID, now))
	}
	if err := u.repo.ReplaceTemplates(ctx, tenantID, providerID, out); err != nil {
		return nil, err
	}
	return u.repo.ListTemplates(ctx, tenantID, providerID)
}

// TemplateFrom copies a Qontak template.
func TemplateFrom(t qontak.Template, tenantID, providerID string, now time.Time) *entities.Template {
	return templateOf(channels.QontakTemplate(t), tenantID, providerID, now)
}

// templateOf copies a template as a driver lists it.
func templateOf(t channels.Template, tenantID, providerID string, now time.Time) *entities.Template {
	return &entities.Template{
		ProviderID: providerID, ID: t.ID, TenantID: tenantID,
		Name: t.Name, Language: t.Language, Category: t.Category,
		Status: t.Status, Body: t.Body, Header: t.Header, Footer: t.Footer, Buttons: t.Buttons,
		Variables: t.Variables, UpdatedAt: now,
	}
}

// rawJSON keeps a JSON value as text, dropping null.
func rawJSON(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	return s
}

// NewTemplate is a template to submit for review.
type NewTemplate struct {
	Name         string
	Category     string
	Language     string
	Body         string
	BodyExamples []string
	HeaderText   string
	Footer       string
}

func (n *NewTemplate) check() error {
	n.Name = strings.TrimSpace(n.Name)
	n.Category = strings.ToUpper(strings.TrimSpace(n.Category))
	n.Language = strings.TrimSpace(n.Language)
	switch {
	case !templateName.MatchString(n.Name) || len(n.Name) > maxTemplateName:
		return invalid("name may hold only lower case letters, digits and underscores")
	case !slices.Contains(templateCategories, n.Category):
		return invalid("category must be one of %s", strings.Join(templateCategories, ", "))
	case n.Language == "" || len(n.Language) > 10:
		return invalid("language is required, such as id or en")
	case strings.TrimSpace(n.Body) == "" || utf8.RuneCountInString(n.Body) > maxTemplateBody:
		return invalid("body is required and must be at most %d characters", maxTemplateBody)
	case utf8.RuneCountInString(n.HeaderText) > maxTemplateHeader:
		return invalid("header_text must be at most %d characters", maxTemplateHeader)
	case utf8.RuneCountInString(n.Footer) > maxTemplateFooter:
		return invalid("footer must be at most %d characters", maxTemplateFooter)
	}
	vars := qontak.Placeholders(n.Body)
	for i, v := range vars {
		if v != strconv.Itoa(i+1) {
			return invalid("the body's values must be numbered {{1}}, {{2}}, ... without gaps")
		}
	}
	if len(n.BodyExamples) != len(vars) {
		return invalid("give one example per value: the body has %d, and %d examples were given", len(vars), len(n.BodyExamples))
	}
	for _, e := range n.BodyExamples {
		if strings.TrimSpace(e) == "" || utf8.RuneCountInString(e) > maxTemplateValue {
			return invalid("an example must be 1 to %d characters", maxTemplateValue)
		}
	}
	return nil
}

// Create submits a template. Meta reviews it; the template webhook, or the
// next sync, brings the verdict.
func (u *Templates) Create(ctx context.Context, tenantID, providerID string, n NewTemplate) error {
	if err := n.check(); err != nil {
		return err
	}
	p, err := u.repo.GetProvider(ctx, tenantID, providerID, true)
	if err != nil {
		return err
	}
	if p == nil {
		return ErrProviderNotFound
	}
	if p.Kind.Or0() == entities.KindTwilio && (n.HeaderText != "" || n.Footer != "") {
		return invalid("Twilio text templates have a body only; leave header_text and footer empty")
	}
	d, err := u.gateway.Driver(p)
	if err != nil {
		return err
	}
	cctx, cancel := withTimeout(ctx)
	defer cancel()
	if err := d.CreateTemplate(cctx, channels.NewTemplate(n)); err != nil {
		if isValidation(err) {
			return invalid("%s", err.Error())
		}
		return providerError(p.Kind, err)
	}
	return nil
}
