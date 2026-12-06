package postgres

import (
	"context"
	"strings"

	"github.com/gsoultan/panmail/internal/storage/ids"
	suppressiontbl "github.com/gsoultan/panmail/internal/storage/pg/suppression"
	"github.com/gsoultan/panmail/internal/suppression/repositories/entities"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgStore is the suppression repository on PostgreSQL. store_lite.gen.go is
// its SQLite twin; edit this file and run `make storm`.
type pgStore struct {
	ex runtime.DB
}

func (s pgStore) Create(ctx context.Context, sup *entities.Suppression) error {
	ins, err := pgSuppressionInsert(sup)
	if err != nil {
		return err
	}
	_, err = ins.Insert(ctx, s.ex)
	return err
}

// CreateMany sends each chunk as one batch of inserts that skip a row already
// present. The conflict is left untargeted, as it always was: the stored row
// is the older, truer record of why the address was suppressed, and
// overwriting a bounce reason with "Imported from a list" loses it.
func (s pgStore) CreateMany(ctx context.Context, sups []*entities.Suppression) (int, error) {
	inserted := 0
	for start := 0; start < len(sups); start += maxRowsPerInsert {
		end := min(start+maxRowsPerInsert, len(sups))
		ops := make([]runtime.BatchOp, 0, end-start)
		for _, sup := range sups[start:end] {
			ins, err := pgSuppressionInsert(sup)
			if err != nil {
				return inserted, err
			}
			op, err := ins.DoNothing().Op()
			if err != nil {
				return inserted, err
			}
			ops = append(ops, op)
		}
		err := s.ex.Batch(ctx, ops, func(_ int, rows runtime.Rows, affected int64, err error) error {
			if rows != nil {
				rows.Close()
			}
			if err != nil {
				return err
			}
			inserted += int(affected)
			return nil
		})
		if err != nil {
			return inserted, err
		}
	}
	return inserted, nil
}

func (s pgStore) Delete(ctx context.Context, tenantID, email string) error {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	_, err = suppressiontbl.New().TenantIDEq(tid).EmailEq(email).DeleteAll(ctx, s.ex)
	return err
}

// GetByEmail returns nil, nil when the address is not suppressed.
func (s pgStore) GetByEmail(ctx context.Context, tenantID, email string) (*entities.Suppression, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := suppressiontbl.New().TenantIDEq(tid).EmailEq(email).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgSuppressionFromRow(r), nil
}

func (s pgStore) List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.Suppression, string, error) {
	offset := db.DecodeOffset(pageToken)
	if pageSize <= 0 {
		pageSize = 20
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, "", nil
	}

	rows, err := suppressiontbl.New().
		TenantIDEq(tid).
		Order(suppressiontbl.CreatedAt.Desc()).
		Limit(int64(pageSize)).
		Offset(int64(offset)).
		List(ctx, s.ex)
	if err != nil {
		return nil, "", err
	}

	var res []*entities.Suppression
	for _, r := range rows {
		res = append(res, pgSuppressionFromRow(r))
	}

	nextPageToken := ""
	if len(res) == pageSize {
		nextPageToken = db.EncodeOffset(offset + pageSize)
	}
	return res, nextPageToken, nil
}

func (s pgStore) GetByEmails(ctx context.Context, tenantID string, emails []string) (map[string]*entities.Suppression, error) {
	found := make(map[string]*entities.Suppression, len(emails))
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return found, nil
	}

	// De-duplicated first: the same address in To and Cc is one lookup, and
	// the caller gets the same answer for both.
	unique := make([]string, 0, len(emails))
	seen := make(map[string]struct{}, len(emails))
	for _, email := range emails {
		normalised := strings.ToLower(strings.TrimSpace(email))
		if normalised == "" {
			continue
		}
		if _, ok := seen[normalised]; ok {
			continue
		}
		seen[normalised] = struct{}{}
		unique = append(unique, normalised)
	}

	for start := 0; start < len(unique); start += maxEmailsPerLookup {
		chunk := unique[start:min(start+maxEmailsPerLookup, len(unique))]
		// An address is unique within a tenant, so a chunk matches at most
		// one row per address; the limit only lifts storm's default.
		//
		// Unordered, because the rows land in a map: storm's default ORDER BY
		// id costs SQLite a temporary B-tree for nothing. And a single
		// address, the usual send, is an equality rather than a one-element
		// IN: on SQLite the list is bound as JSON and unpacked through
		// json_each, which roughly doubled the cost of this lookup against
		// the plain statement it replaced.
		q := suppressiontbl.New().TenantIDEq(tid).Unordered()
		if len(chunk) == 1 {
			q = q.EmailEq(chunk[0])
		} else {
			q = q.EmailIn(chunk...)
		}
		rows, err := q.Limit(int64(len(chunk))).List(ctx, s.ex)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			sup := pgSuppressionFromRow(r)
			found[strings.ToLower(strings.TrimSpace(sup.Email))] = sup
		}
	}
	return found, nil
}

func pgSuppressionInsert(sup *entities.Suppression) (*suppressiontbl.Ins, error) {
	id, err := ids.Parse(sup.ID)
	if err != nil {
		return nil, err
	}
	tid, err := ids.Parse(sup.TenantID)
	if err != nil {
		return nil, err
	}
	ins := suppressiontbl.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetEmail(sup.Email)
	ins.SetReason(sup.Reason)
	ins.SetCreatedAt(sup.CreatedAt)
	return &ins, nil
}

func pgSuppressionFromRow(r suppressiontbl.Row) *entities.Suppression {
	return &entities.Suppression{
		ID:        ids.String(r.ID),
		TenantID:  ids.String(r.TenantID),
		Email:     r.Email,
		Reason:    r.Reason.V,
		CreatedAt: r.CreatedAt,
	}
}
