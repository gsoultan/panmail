package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/smtp_submission/entities"
	"github.com/gsoultan/panmail/internal/storage/pg/smtpsubmission"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgConfig is the listener's configuration on PostgreSQL. store_lite.gen.go
// is its SQLite twin; edit this file and run `make storm`.
type pgConfig struct {
	ex runtime.DB
}

// get reads the row with its private key still sealed.
func (s pgConfig) get(ctx context.Context) (*entities.Config, bool, error) {
	r, ok, err := smtpsubmission.New().IDEq(configRowID).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, false, err
	}
	return &entities.Config{
		Enabled:           r.Enabled,
		BindScope:         entities.BindScope(r.BindScope),
		Port:              int(r.Port),
		TLSCertPEM:        r.TlsCertificate,
		TLSKeyPEM:         r.TlsPrivateKey,
		AllowInsecureAuth: r.AllowInsecureAuth,
		UpdatedAt:         r.UpdatedAt,
	}, true, nil
}

// save writes the whole row, inserting it the first time.
func (s pgConfig) save(ctx context.Context, cfg *entities.Config, sealedKey string) error {
	ins := smtpsubmission.Create()
	ins.SetID(configRowID)
	ins.SetEnabled(cfg.Enabled)
	ins.SetBindScope(string(cfg.BindScope))
	ins.SetPort(int32(cfg.Port))
	ins.SetTlsCertificate(cfg.TLSCertPEM)
	ins.SetTlsPrivateKey(sealedKey)
	ins.SetAllowInsecureAuth(cfg.AllowInsecureAuth)
	ins.SetUpdatedAt(cfg.UpdatedAt.UTC())
	_, err := ins.OnConflictID().Insert(ctx, s.ex)
	return err
}

func (s pgConfig) storedKey(ctx context.Context) (string, bool, error) {
	r, ok, err := smtpsubmission.New().IDEq(configRowID).One(ctx, s.ex)
	return r.TlsPrivateKey, ok, err
}

func (s pgConfig) setStoredKey(ctx context.Context, sealed string) error {
	m := smtpsubmission.MutateKey(configRowID)
	m.SetTlsPrivateKey(sealed)
	_, err := smtpsubmission.New().IDEq(configRowID).UpdateAll(ctx, s.ex, m)
	return err
}
