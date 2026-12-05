package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/storage/ids"
	templatetbl "github.com/gsoultan/panmail/internal/storage/pg/template"
	"github.com/gsoultan/panmail/internal/template/repositories/entities"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgStore is the template repository on PostgreSQL. store_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgStore struct {
	ex runtime.DB
}

func (s pgStore) Create(ctx context.Context, t *entities.Template) error {
	id, err := ids.Parse(t.ID)
	if err != nil {
		return err
	}
	tenantID, err := ids.Parse(t.TenantID)
	if err != nil {
		return err
	}
	ins := templatetbl.Create()
	ins.SetID(id)
	ins.SetTenantID(tenantID)
	ins.SetName(t.Name)
	ins.SetSubject(t.Subject)
	ins.SetBodyHtml(t.BodyHTML)
	ins.SetBodyText(t.BodyText)
	ins.SetDesign(t.Design)
	ins.SetCreatedAt(t.CreatedAt)
	ins.SetUpdatedAt(t.UpdatedAt)
	_, err = ins.Insert(ctx, s.ex)
	return err
}

// GetByID returns nil, nil when the template does not exist in that tenant.
func (s pgStore) GetByID(ctx context.Context, tenantID, id string) (*entities.Template, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := templatetbl.New().TenantIDEq(tid).IDEq(key).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgTemplateFromRow(r), nil
}

func (s pgStore) List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.Template, string, error) {
	offset := db.DecodeOffset(pageToken)
	if pageSize <= 0 {
		pageSize = 20
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, "", nil
	}

	rows, err := templatetbl.New().
		TenantIDEq(tid).
		Order(templatetbl.CreatedAt.Desc()).
		Limit(int64(pageSize)).
		Offset(int64(offset)).
		List(ctx, s.ex)
	if err != nil {
		return nil, "", err
	}

	var res []*entities.Template
	for _, r := range rows {
		res = append(res, pgTemplateFromRow(r))
	}

	nextPageToken := ""
	if len(res) == pageSize {
		nextPageToken = db.EncodeOffset(offset + pageSize)
	}
	return res, nextPageToken, nil
}

func (s pgStore) Update(ctx context.Context, t *entities.Template) error {
	tid, err := ids.Lookup(t.TenantID)
	if err != nil {
		return nil
	}
	key, err := ids.Lookup(t.ID)
	if err != nil {
		return nil
	}
	m := templatetbl.MutateKey(key)
	m.SetName(t.Name)
	m.SetSubject(t.Subject)
	m.SetBodyHtml(t.BodyHTML)
	m.SetBodyText(t.BodyText)
	m.SetDesign(t.Design)
	m.SetUpdatedAt(t.UpdatedAt)
	_, err = templatetbl.New().TenantIDEq(tid).IDEq(key).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgStore) Delete(ctx context.Context, tenantID, id string) error {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	_, err = templatetbl.New().TenantIDEq(tid).IDEq(key).DeleteAll(ctx, s.ex)
	return err
}

func pgTemplateFromRow(r templatetbl.Row) *entities.Template {
	return &entities.Template{
		ID:        ids.String(r.ID),
		TenantID:  ids.String(r.TenantID),
		Name:      r.Name,
		Subject:   r.Subject,
		BodyHTML:  r.BodyHtml,
		BodyText:  r.BodyText,
		Design:    r.Design.V,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}
