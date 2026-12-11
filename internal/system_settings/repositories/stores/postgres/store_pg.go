package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	settingstbl "github.com/gsoultan/panmail/internal/storage/pg/systemsetting"
	"github.com/gsoultan/panmail/internal/system_settings/entities"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgStore is the settings repository on PostgreSQL. store_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgStore struct {
	ex runtime.DB
}

// pgSettingsRow is the one row the table holds.
const pgSettingsRow = 1

func (s pgStore) Get(ctx context.Context) (*entities.Settings, error) {
	r, ok, err := settingstbl.New().IDEq(pgSettingsRow).One(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Nothing stored yet. Not an error — the caller applies defaults.
		return nil, nil
	}

	out := entities.Settings{
		BaseURL:                 r.BaseURL,
		MessageRetentionDays:    int(r.MessageRetentionDays),
		OutboxRetentionDays:     int(r.OutboxRetentionDays),
		AppLogRetentionDays:     int(r.AppLogRetentionDays),
		InboundRetentionDays:    int(r.InboundRetentionDays),
		ArchiveRetentionDays:    int(r.ArchiveRetentionDays),
		QuarantineRetentionDays: int(r.QuarantineRetentionDays),
		AnalyticsRetentionDays:  int(r.AnalyticsRetentionDays),
		UpdatedAt:               r.UpdatedAt,
	}
	if r.RetryPattern.Valid && len(r.RetryPattern.V) > 0 {
		_ = r.RetryPattern.V.Unmarshal(&out.RetryPattern)
	}
	// NULL stays nil rather than becoming zero. The difference is the whole
	// reason these two columns are nullable; see the migration.
	if r.LogRetentionDays.Valid {
		v := int(r.LogRetentionDays.V)
		out.LogRetentionDays = &v
	}
	if r.WebhookRetentionDays.Valid {
		v := int(r.WebhookRetentionDays.V)
		out.WebhookRetentionDays = &v
	}
	// NULL stays "" rather than becoming a level, so the caller can tell an
	// unset column from a chosen one.
	if r.ContentRedaction.Valid {
		out.ContentRedaction = r.ContentRedaction.V
	}
	if r.UpdateMode.Valid {
		out.UpdateMode = r.UpdateMode.V
	}
	return &out, nil
}

// Save writes the settings, creating the row if it is absent.
func (s pgStore) Save(ctx context.Context, in *entities.Settings) error {
	ins, err := pgSettingsInsert(in)
	if err != nil {
		return err
	}
	_, err = ins.OnConflictID().Insert(ctx, s.ex)
	return err
}

// Seed writes the settings only if no row exists. A conflict is how a second
// instance learns it was not the one that seeded.
func (s pgStore) Seed(ctx context.Context, in *entities.Settings) (bool, error) {
	ins, err := pgSettingsInsert(in)
	if err != nil {
		return false, err
	}
	_, err = ins.OnConflictID().DoNothing().Insert(ctx, s.ex)
	if errors.Is(err, runtime.ErrConflict) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// pgSettingsInsert renders the settings as the insert both writes share.
func pgSettingsInsert(in *entities.Settings) (*settingstbl.Ins, error) {
	ins := settingstbl.Create()
	ins.SetID(pgSettingsRow)
	ins.SetBaseURL(in.BaseURL)

	// An empty pattern is stored as SQL NULL rather than as "null" or "[]", so
	// that reading it back gives an empty slice and the caller's own default
	// applies.
	if len(in.RetryPattern) > 0 {
		encoded, err := json.Marshal(in.RetryPattern)
		if err != nil {
			return nil, err
		}
		ins.SetRetryPattern(runtime.JSON(encoded))
	} else {
		ins.SetRetryPatternNull()
	}

	// Nil keeps "never set" apart from "set to forever" on the way in, the
	// way Get keeps them apart on the way out.
	if in.LogRetentionDays != nil {
		ins.SetLogRetentionDays(int32(*in.LogRetentionDays))
	} else {
		ins.SetLogRetentionDaysNull()
	}
	if in.WebhookRetentionDays != nil {
		ins.SetWebhookRetentionDays(int32(*in.WebhookRetentionDays))
	} else {
		ins.SetWebhookRetentionDaysNull()
	}

	ins.SetMessageRetentionDays(int32(in.MessageRetentionDays))
	ins.SetOutboxRetentionDays(int32(in.OutboxRetentionDays))
	ins.SetAppLogRetentionDays(int32(in.AppLogRetentionDays))
	ins.SetInboundRetentionDays(int32(in.InboundRetentionDays))
	ins.SetArchiveRetentionDays(int32(in.ArchiveRetentionDays))
	ins.SetQuarantineRetentionDays(int32(in.QuarantineRetentionDays))
	ins.SetAnalyticsRetentionDays(int32(in.AnalyticsRetentionDays))

	// Empty writes SQL NULL rather than an empty string, keeping "never
	// chosen" a single representation instead of two.
	if in.ContentRedaction != "" {
		ins.SetContentRedaction(in.ContentRedaction)
	} else {
		ins.SetContentRedactionNull()
	}
	if in.UpdateMode != "" {
		ins.SetUpdateMode(in.UpdateMode)
	} else {
		ins.SetUpdateModeNull()
	}

	updatedAt := in.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	ins.SetUpdatedAt(updatedAt)
	return &ins, nil
}
