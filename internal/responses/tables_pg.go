package responses

import (
	"context"
	"time"

	"github.com/gsoultan/storm/v2/runtime"

	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/providerresponse"
)

// pgResponses is the responses on PostgreSQL. tables_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgResponses struct {
	ex runtime.DB
}

func (s pgResponses) save(ctx context.Context, rs []Response) error {
	if len(rs) == 0 {
		return nil
	}
	ops := make([]runtime.BatchOp, 0, len(rs))
	for _, r := range rs {
		tid, err := ids.Parse(r.TenantID)
		if err != nil {
			return err
		}
		ins := providerresponse.Create()
		ins.SetTenantID(tid)
		ins.SetMessageID(r.MessageID)
		ins.SetSubject(r.Subject)
		ins.SetKind(int16(r.Kind))
		ins.SetChannel(int16(r.Channel))
		ins.SetSource(r.Source)
		ins.SetVia(r.Via)
		ins.SetHttpStatus(int32(r.HTTPStatus))
		ins.SetBody(r.Body)
		ins.SetExternalID(r.ExternalID)
		ins.SetAt(r.At.UnixMilli())
		op, err := ins.OnConflictTenantIDMessageIDSubjectKind().Op()
		if err != nil {
			return err
		}
		ops = append(ops, op)
	}
	return runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		return ex.Batch(ctx, ops, func(_ int, rows runtime.Rows, _ int64, err error) error {
			if rows != nil {
				rows.Close()
			}
			return err
		})
	})
}

func (s pgResponses) list(ctx context.Context, tenantID, messageID string) ([]Response, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	rows, err := providerresponse.New().TenantIDEq(tid).MessageIDEq(messageID).Limit(maxListed).All(ctx, s.ex, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Response, len(rows))
	for i, r := range rows {
		out[i] = Response{
			TenantID: tenantID, MessageID: r.MessageID, Subject: r.Subject, Kind: Kind(r.Kind), Channel: Channel(r.Channel),
			Source: r.Source, Via: r.Via, HTTPStatus: int(r.HttpStatus), Body: r.Body, ExternalID: r.ExternalID,
			At: time.UnixMilli(r.At).UTC(),
		}
	}
	return out, nil
}

func (s pgResponses) external(ctx context.Context, tenantID, externalID string) (string, string, bool, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil || externalID == "" {
		return "", "", false, nil
	}
	r, ok, err := providerresponse.New().TenantIDEq(tid).ExternalIDEq(externalID).One(ctx, s.ex)
	return r.MessageID, r.Subject, ok, err
}

func (s pgResponses) prune(ctx context.Context, ch Channel, before time.Time) (int64, error) {
	return providerresponse.New().ChannelEq(int16(ch)).AtLt(before.UnixMilli()).DeleteAll(ctx, s.ex)
}
