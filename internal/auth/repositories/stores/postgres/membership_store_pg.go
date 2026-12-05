package postgres

import (
	"context"
	"time"

	"github.com/gsoultan/panmail/internal/auth/entities"
	"github.com/gsoultan/panmail/internal/storage/ids"
	tenanttbl "github.com/gsoultan/panmail/internal/storage/pg/tenant"
	"github.com/gsoultan/panmail/internal/storage/pg/usertenant"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgMembershipStore is the membership repository on PostgreSQL.
// membership_store_lite.gen.go is its SQLite twin; edit this file and run
// `make storm`.
type pgMembershipStore struct {
	ex runtime.DB
}

// pgMaxMemberships bounds one user's membership list, far above any real
// count, to lift storm's default page of a thousand without removing the cap.
const pgMaxMemberships = 100_000

// Assign creates the membership, or changes the role of one that exists.
// created_at is immutable in the model, so a re-assignment keeps it.
func (s pgMembershipStore) Assign(ctx context.Context, m *entities.UserTenant) error {
	uid, err := ids.Parse(m.UserID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(m.TenantID)
	if err != nil {
		return err
	}
	ins := usertenant.Create()
	ins.SetUserID(uid)
	ins.SetTenantID(tid)
	ins.SetRole(m.Role)
	ins.SetCreatedAt(m.CreatedAt)
	ins.SetUpdatedAt(m.UpdatedAt)
	_, err = ins.OnConflictUserIDTenantID().Insert(ctx, s.ex)
	return err
}

func (s pgMembershipStore) Remove(ctx context.Context, userID, tenantID string) error {
	uid, err := ids.Lookup(userID)
	if err != nil {
		return nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	_, err = usertenant.New().UserIDEq(uid).TenantIDEq(tid).DeleteAll(ctx, s.ex)
	return err
}

// Get returns nil, nil when the user has no membership in the tenant.
func (s pgMembershipStore) Get(ctx context.Context, userID, tenantID string) (*entities.UserTenant, error) {
	uid, err := ids.Lookup(userID)
	if err != nil {
		return nil, nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := usertenant.New().UserIDEq(uid).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgMembershipFromRow(r, ""), nil
}

// ListByUser lists the user's memberships with each tenant's name, ordered by
// that name. The tenants are read in that order by the database, so the order
// follows its collation exactly as the join this replaced did.
func (s pgMembershipStore) ListByUser(ctx context.Context, userID string) ([]*entities.UserTenant, error) {
	uid, err := ids.Lookup(userID)
	if err != nil {
		return nil, nil
	}
	rows, err := usertenant.New().UserIDEq(uid).Limit(pgMaxMemberships).List(ctx, s.ex)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	byTenant := make(map[[16]byte]usertenant.Row, len(rows))
	tenantIDs := make([][16]byte, 0, len(rows))
	for _, r := range rows {
		byTenant[r.TenantID] = r
		tenantIDs = append(tenantIDs, r.TenantID)
	}

	tenants, err := tenanttbl.New().
		IDIn(tenantIDs...).
		Order(tenanttbl.Name.Asc()).
		Limit(int64(len(tenantIDs))).
		List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	memberships := make([]*entities.UserTenant, 0, len(tenants))
	for _, t := range tenants {
		memberships = append(memberships, pgMembershipFromRow(byTenant[t.ID], t.Name))
	}
	return memberships, nil
}

func (s pgMembershipStore) UpdateRole(ctx context.Context, userID, tenantID, role string) error {
	uid, err := ids.Lookup(userID)
	if err != nil {
		return nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	m := usertenant.MutateKey(uid, tid)
	m.SetRole(role)
	m.SetUpdatedAt(time.Now())
	_, err = usertenant.New().UserIDEq(uid).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgMembershipStore) RemoveAllForUser(ctx context.Context, userID string) error {
	uid, err := ids.Lookup(userID)
	if err != nil {
		return nil
	}
	_, err = usertenant.New().UserIDEq(uid).DeleteAll(ctx, s.ex)
	return err
}

func pgMembershipFromRow(r usertenant.Row, tenantName string) *entities.UserTenant {
	return &entities.UserTenant{
		UserID:     ids.String(r.UserID),
		TenantID:   ids.String(r.TenantID),
		TenantName: tenantName,
		Role:       r.Role,
		CreatedAt:  r.CreatedAt,
		UpdatedAt:  r.UpdatedAt,
	}
}
