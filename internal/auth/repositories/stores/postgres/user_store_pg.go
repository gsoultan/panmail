package postgres

import (
	"context"
	"database/sql"
	"time"

	"github.com/gsoultan/panmail/internal/auth/entities"
	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg"
	usertbl "github.com/gsoultan/panmail/internal/storage/pg/user"
	"github.com/gsoultan/panmail/internal/storage/pg/usertenant"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgUserStore is the user repository on PostgreSQL. user_store_lite.gen.go is
// its SQLite twin; edit this file and run `make storm`.
type pgUserStore struct {
	ex runtime.DB
}

func (s pgUserStore) Create(ctx context.Context, u *entities.User) error {
	id, err := ids.Parse(u.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(u.TenantID)
	if err != nil {
		return err
	}
	ins := usertbl.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetEmail(u.Email)
	ins.SetPassword(u.Password)
	ins.SetName(u.Name)
	ins.SetRole(u.Role)
	ins.SetTwoFactorEnabled(u.TwoFactorEnabled)
	ins.SetTwoFactorSecret(u.TwoFactorSecret)
	ins.SetCreatedAt(u.CreatedAt)
	ins.SetUpdatedAt(u.UpdatedAt)
	_, err = ins.Insert(ctx, s.ex)
	return err
}

// GetByEmail reports sql.ErrNoRows when no user has that address.
func (s pgUserStore) GetByEmail(ctx context.Context, email string) (*entities.User, error) {
	r, ok, err := usertbl.New().EmailEq(email).One(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, sql.ErrNoRows
	}
	return pgUserFromRow(r), nil
}

// GetByID reports sql.ErrNoRows when no user has that id.
func (s pgUserStore) GetByID(ctx context.Context, id string) (*entities.User, error) {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, err
	}
	r, ok, err := usertbl.New().IDEq(key).One(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, sql.ErrNoRows
	}
	return pgUserFromRow(r), nil
}

// ListByTenantID lists the users with a membership in the tenant, newest
// first. Each carries the role of that membership, except a super admin, whose
// role is global and wins over any membership's.
func (s pgUserStore) ListByTenantID(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.User, string, error) {
	offset := db.DecodeOffset(pageToken)
	if pageSize <= 0 {
		pageSize = 20
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, "", nil
	}

	rows, err := pg.UserHavingMemberships(
		usertbl.New().
			Order(usertbl.CreatedAt.Desc()).
			Limit(int64(pageSize)).
			Offset(int64(offset)),
		usertenant.TenantID.Eq(tid),
	).All(ctx, s.ex)
	if err != nil {
		return nil, "", err
	}
	if len(rows) == 0 {
		return nil, "", nil
	}

	// The page's memberships in this tenant, one per user, for their roles.
	userIDs := make([][16]byte, len(rows))
	for i, r := range rows {
		userIDs[i] = r.ID
	}
	memberships, err := usertenant.New().
		TenantIDEq(tid).
		UserIDIn(userIDs...).
		Limit(int64(len(userIDs))).
		List(ctx, s.ex)
	if err != nil {
		return nil, "", err
	}
	roles := make(map[[16]byte]string, len(memberships))
	for _, m := range memberships {
		roles[m.UserID] = m.Role
	}

	users := make([]*entities.User, 0, len(rows))
	for _, r := range rows {
		u := pgUserFromRow(r)
		if u.Role != entities.RoleSuperAdmin {
			u.Role = roles[r.ID]
		}
		users = append(users, u)
	}

	nextPageToken := ""
	if len(users) == pageSize {
		nextPageToken = db.EncodeOffset(offset + pageSize)
	}
	return users, nextPageToken, nil
}

func (s pgUserStore) UpdateRole(ctx context.Context, id string, role string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := usertbl.MutateKey(key)
	m.SetRole(role)
	m.SetUpdatedAt(time.Now())
	_, err = usertbl.New().IDEq(key).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgUserStore) UpdatePassword(ctx context.Context, id string, passwordHash string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return err
	}
	m := usertbl.MutateKey(key)
	m.SetPassword(passwordHash)
	m.SetUpdatedAt(time.Now())
	n, err := usertbl.New().IDEq(key).UpdateAll(ctx, s.ex, m)
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s pgUserStore) UpdateTwoFactor(ctx context.Context, id string, enabled bool, secret string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := usertbl.MutateKey(key)
	m.SetTwoFactorEnabled(enabled)
	m.SetTwoFactorSecret(secret)
	m.SetUpdatedAt(time.Now())
	_, err = usertbl.New().IDEq(key).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgUserStore) Delete(ctx context.Context, id string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	_, err = usertbl.New().IDEq(key).DeleteAll(ctx, s.ex)
	return err
}

func (s pgUserStore) Count(ctx context.Context) (int, error) {
	n, err := usertbl.New().Count(ctx, s.ex)
	return int(n), err
}

func pgUserFromRow(r usertbl.Row) *entities.User {
	return &entities.User{
		ID:               ids.String(r.ID),
		TenantID:         ids.String(r.TenantID),
		Email:            r.Email,
		Password:         r.Password,
		Name:             r.Name,
		Role:             r.Role,
		TwoFactorEnabled: r.TwoFactorEnabled,
		TwoFactorSecret:  r.TwoFactorSecret.V,
		CreatedAt:        r.CreatedAt,
		UpdatedAt:        r.UpdatedAt,
	}
}
