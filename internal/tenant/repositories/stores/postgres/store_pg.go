package postgres

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg"
	"github.com/gsoultan/panmail/internal/storage/pg/apikey"
	"github.com/gsoultan/panmail/internal/storage/pg/emailprovider"
	"github.com/gsoultan/panmail/internal/storage/pg/outbox"
	"github.com/gsoultan/panmail/internal/storage/pg/suppression"
	"github.com/gsoultan/panmail/internal/storage/pg/template"
	tenanttbl "github.com/gsoultan/panmail/internal/storage/pg/tenant"
	"github.com/gsoultan/panmail/internal/storage/pg/user"
	"github.com/gsoultan/panmail/internal/storage/pg/usertenant"
	"github.com/gsoultan/panmail/internal/storage/pg/webhook"
	"github.com/gsoultan/panmail/internal/tenant/entities"
	"github.com/gsoultan/panmail/internal/tenant/repositories"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgStore is the tenant repository on PostgreSQL. store_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgStore struct {
	ex runtime.DB
}

func (s pgStore) Create(ctx context.Context, t *entities.Tenant) error {
	id, err := ids.Parse(t.ID)
	if err != nil {
		return err
	}
	retryPatternJSON, _ := json.Marshal(t.RetryPattern)
	ins := tenanttbl.Create()
	ins.SetID(id)
	ins.SetName(t.Name)
	ins.SetRetryPattern(runtime.JSON(retryPatternJSON))
	ins.SetSendRatePerMinute(int32(t.SendRatePerMinute))
	ins.SetSendBurst(int32(t.SendBurst))
	ins.SetCreatedAt(t.CreatedAt)
	ins.SetUpdatedAt(t.UpdatedAt)
	_, err = ins.Insert(ctx, s.ex)
	return err
}

func (s pgStore) GetByID(ctx context.Context, id string) (*entities.Tenant, error) {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, err
	}
	r, ok, err := tenanttbl.New().IDEq(key).One(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, sql.ErrNoRows
	}
	return pgTenantFromRow(r), nil
}

func (s pgStore) List(ctx context.Context, pageSize int, pageToken string) ([]*entities.Tenant, string, error) {
	offset := db.DecodeOffset(pageToken)
	if pageSize <= 0 {
		pageSize = 20
	}

	rows, err := tenanttbl.New().
		Order(tenanttbl.CreatedAt.Desc()).
		Limit(int64(pageSize)).
		Offset(int64(offset)).
		List(ctx, s.ex)
	if err != nil {
		return nil, "", err
	}

	var tenants []*entities.Tenant
	for _, r := range rows {
		tenants = append(tenants, pgTenantFromRow(r))
	}

	nextPageToken := ""
	if len(tenants) == pageSize {
		nextPageToken = db.EncodeOffset(offset + pageSize)
	}
	return tenants, nextPageToken, nil
}

func (s pgStore) Update(ctx context.Context, t *entities.Tenant) error {
	id, err := ids.Lookup(t.ID)
	if err != nil {
		// No row can have this id, and an UPDATE matching nothing was never
		// an error here.
		return nil
	}
	retryPatternJSON, _ := json.Marshal(t.RetryPattern)
	m := tenanttbl.MutateKey(id)
	m.SetName(t.Name)
	m.SetRetryPattern(runtime.JSON(retryPatternJSON))
	m.SetSendRatePerMinute(int32(t.SendRatePerMinute))
	m.SetSendBurst(int32(t.SendBurst))
	m.SetUpdatedAt(t.UpdatedAt)
	_, err = tenanttbl.New().IDEq(id).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgStore) Delete(ctx context.Context, id string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	_, err = tenanttbl.New().IDEq(key).DeleteAll(ctx, s.ex)
	return err
}

// CountDependents counts every row whose foreign key to tenants would refuse
// the delete. A user's home membership is counted with the user, so
// user_tenants counts only the guests lent to this tenant from elsewhere.
func (s pgStore) CountDependents(ctx context.Context, id string) (repositories.Dependents, error) {
	var d repositories.Dependents
	key, err := ids.Lookup(id)
	if err != nil {
		return d, nil
	}
	counts := []struct {
		dst *int
		n   func() (int64, error)
	}{
		{&d.Users, func() (int64, error) { return user.New().TenantIDEq(key).Count(ctx, s.ex) }},
		{&d.GuestMembers, func() (int64, error) {
			return pg.UserTenantNotHavingUser(usertenant.New().TenantIDEq(key), user.TenantID.Eq(key)).Count(ctx, s.ex)
		}},
		{&d.EmailProviders, func() (int64, error) { return emailprovider.New().TenantIDEq(key).Count(ctx, s.ex) }},
		{&d.ApiKeys, func() (int64, error) { return apikey.New().TenantIDEq(key).Count(ctx, s.ex) }},
		{&d.Templates, func() (int64, error) { return template.New().TenantIDEq(key).Count(ctx, s.ex) }},
		{&d.Suppressions, func() (int64, error) { return suppression.New().TenantIDEq(key).Count(ctx, s.ex) }},
		{&d.Webhooks, func() (int64, error) { return webhook.New().TenantIDEq(key).Count(ctx, s.ex) }},
		{&d.OutboxMessages, func() (int64, error) { return outbox.New().TenantIDEq(key).Count(ctx, s.ex) }},
	}
	for _, c := range counts {
		n, err := c.n()
		if err != nil {
			return repositories.Dependents{}, err
		}
		*c.dst = int(n)
	}
	return d, nil
}

func pgTenantFromRow(r tenanttbl.Row) *entities.Tenant {
	t := &entities.Tenant{
		ID:                ids.String(r.ID),
		Name:              r.Name,
		SendRatePerMinute: int(r.SendRatePerMinute),
		SendBurst:         int(r.SendBurst),
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
	}
	if r.RetryPattern.Valid {
		_ = r.RetryPattern.V.Unmarshal(&t.RetryPattern)
	}
	return t
}
