package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gsoultan/panmail/internal/emailfilter"
	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/filteredmessage"
	"github.com/gsoultan/panmail/internal/storage/pg/filterrule"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgTables is the filter tables on PostgreSQL. tables_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgTables struct {
	ex runtime.DB
}

// ---------------------------------------------------------------- rules

func (s pgTables) createRule(ctx context.Context, r *emailfilter.Rule, enc encodedRule, now time.Time) error {
	id, err := ids.Parse(r.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(r.TenantID)
	if err != nil {
		return err
	}
	ins := filterrule.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetName(r.Name)
	ins.SetDirection(string(r.Direction))
	ins.SetAction(string(r.Action))
	ins.SetPriority(int32(r.Priority))
	ins.SetEnabled(r.Enabled)
	ins.SetConditions(runtime.JSON(enc.conditions))
	if enc.hasExceptions {
		ins.SetExceptions(runtime.JSON(enc.exceptions))
	} else {
		ins.SetExceptionsNull()
	}
	ins.SetTag(r.Tag)
	ins.SetCreatedAt(now)
	ins.SetUpdatedAt(now)
	_, err = ins.Insert(ctx, s.ex)
	return err
}

func (s pgTables) updateRule(ctx context.Context, r *emailfilter.Rule, enc encodedRule, now time.Time) (int64, error) {
	id, err := ids.Lookup(r.ID)
	if err != nil {
		return 0, nil
	}
	tid, err := ids.Lookup(r.TenantID)
	if err != nil {
		return 0, nil
	}
	m := filterrule.MutateKey(id)
	m.SetName(r.Name)
	m.SetDirection(string(r.Direction))
	m.SetAction(string(r.Action))
	m.SetPriority(int32(r.Priority))
	m.SetEnabled(r.Enabled)
	m.SetConditions(runtime.JSON(enc.conditions))
	if enc.hasExceptions {
		m.SetExceptions(runtime.JSON(enc.exceptions))
	} else {
		m.SetExceptionsNull()
	}
	m.SetTag(r.Tag)
	m.SetUpdatedAt(now)
	return filterrule.New().TenantIDEq(tid).IDEq(id).UpdateAll(ctx, s.ex, m)
}

func (s pgTables) deleteRule(ctx context.Context, tenantID, id string) (int64, error) {
	key, err := ids.Lookup(id)
	if err != nil {
		return 0, nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return 0, nil
	}
	return filterrule.New().TenantIDEq(tid).IDEq(key).DeleteAll(ctx, s.ex)
}

func (s pgTables) getRule(ctx context.Context, tenantID, id string) (*emailfilter.Rule, error) {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := filterrule.New().TenantIDEq(tid).IDEq(key).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgRuleFromRow(r)
}

func (s pgTables) listRules(ctx context.Context, tenantID string) ([]emailfilter.Rule, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	return pgRules(filterrule.New().
		TenantIDEq(tid).
		Order(filterrule.Direction.Asc(), filterrule.Priority.Asc(), filterrule.Name.Asc()).
		Limit(maxRulesPerTenant).
		List(ctx, s.ex))
}

// enabledRules is the read the send path performs on every message, which is
// why it is indexed and why it asks the database for the ordering rather than
// sorting in Go.
func (s pgTables) enabledRules(ctx context.Context, tenantID string, direction emailfilter.Direction) ([]emailfilter.Rule, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	return pgRules(filterrule.New().
		TenantIDEq(tid).
		DirectionEq(string(direction)).
		EnabledEq(true).
		Order(filterrule.Priority.Asc(), filterrule.ID.Asc()).
		Limit(maxRulesPerTenant).
		List(ctx, s.ex))
}

func pgRules(rows []filterrule.Row, err error) ([]emailfilter.Rule, error) {
	if err != nil {
		return nil, err
	}
	var rules []emailfilter.Rule
	for _, r := range rows {
		rule, err := pgRuleFromRow(r)
		if err != nil {
			return nil, err
		}
		rules = append(rules, *rule)
	}
	return rules, nil
}

func pgRuleFromRow(r filterrule.Row) (*emailfilter.Rule, error) {
	rule := &emailfilter.Rule{
		ID:        ids.String(r.ID),
		TenantID:  ids.String(r.TenantID),
		Name:      r.Name,
		Direction: emailfilter.Direction(r.Direction),
		Action:    emailfilter.Action(r.Action),
		Priority:  int(r.Priority),
		Enabled:   r.Enabled,
		Tag:       r.Tag.V,
	}
	var exceptions []byte
	if r.Exceptions.Valid {
		exceptions = r.Exceptions.V
	}
	if err := decodeRule(rule, r.Conditions, exceptions); err != nil {
		return nil, err
	}
	return rule, nil
}

// ---------------------------------------------------------------- quarantine

func (s pgTables) createFiltered(ctx context.Context, m *emailfilter.FilteredMessage, enc encodedFiltered) error {
	id, err := ids.Parse(m.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(m.TenantID)
	if err != nil {
		return err
	}
	ins := filteredmessage.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetDirection(string(m.Direction))
	// An empty optional stays out of the column, so a lookup sees NULL
	// rather than an id of nothing.
	if v, ok, err := pgOptionalID(m.RuleID); err != nil {
		return fmt.Errorf("rule id: %w", err)
	} else if ok {
		ins.SetRuleID(v)
	} else {
		ins.SetRuleIDNull()
	}
	ins.SetRuleName(m.RuleName)
	ins.SetAction(string(m.Action))
	ins.SetStatus(string(m.Status))
	if v, ok, err := pgOptionalID(m.MessageID); err != nil {
		return fmt.Errorf("message id: %w", err)
	} else if ok {
		ins.SetMessageID(v)
	} else {
		ins.SetMessageIDNull()
	}
	if v, ok, err := pgOptionalID(m.ProviderID); err != nil {
		return fmt.Errorf("provider id: %w", err)
	} else if ok {
		ins.SetProviderID(v)
	} else {
		ins.SetProviderIDNull()
	}
	ins.SetFromAddress(m.From)
	ins.SetRecipients(runtime.JSON(enc.recipients))
	ins.SetSubject(m.Subject)
	ins.SetSizeBytes(m.SizeBytes)
	ins.SetAttachmentCount(int32(m.AttachmentCount))
	ins.SetAttachmentNames(runtime.JSON(enc.attachmentNames))
	ins.SetMatched(runtime.JSON(enc.matched))
	if m.PayloadRef != "" {
		ins.SetPayloadRef(m.PayloadRef)
	} else {
		ins.SetPayloadRefNull()
	}
	ins.SetCreatedAt(m.CreatedAt.UTC())
	if m.ExpiresAt != nil {
		ins.SetExpiresAt(m.ExpiresAt.UTC())
	} else {
		ins.SetExpiresAtNull()
	}
	_, err = ins.Insert(ctx, s.ex)
	return err
}

func (s pgTables) getFiltered(ctx context.Context, tenantID, id string) (*emailfilter.FilteredMessage, error) {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := filteredmessage.New().TenantIDEq(tid).IDEq(key).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgFilteredFromRow(r)
}

func (s pgTables) listFiltered(ctx context.Context, tenantID string, f emailfilter.QuarantineFilter, limit int) ([]emailfilter.FilteredMessage, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := filteredmessage.New().TenantIDEq(tid)
	if f.Direction != "" {
		q = q.DirectionEq(string(f.Direction))
	}
	if f.Status != "" {
		q = q.StatusEq(string(f.Status))
	}
	q = q.Order(filteredmessage.ID.Asc()).Limit(int64(limit))
	if f.PageToken != "" {
		after, err := ids.Lookup(f.PageToken)
		if err != nil {
			return nil, fmt.Errorf("malformed page token")
		}
		q = q.After(filteredmessage.Row{ID: after})
	}
	rows, err := q.List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	return pgFilteredList(rows)
}

// reviewFiltered moves a message out of PENDING, and only out of PENDING.
//
// The status check is in the predicate rather than in a read before the
// write. Two reviewers pressing release at the same moment is not a rare
// race: it is what happens when a queue is worked by more than one person,
// and the losing update has to affect no row rather than send the mail a
// second time.
func (s pgTables) reviewFiltered(ctx context.Context, tenantID, id string, status emailfilter.Status, reviewedBy, note string, at time.Time) (int64, error) {
	key, err := ids.Lookup(id)
	if err != nil {
		return 0, nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return 0, nil
	}
	m := filteredmessage.MutateKey(key)
	m.SetStatus(string(status))
	m.SetReviewedBy(reviewedBy)
	m.SetReviewedAt(at.UTC())
	m.SetReviewNote(note)
	return filteredmessage.New().
		TenantIDEq(tid).
		IDEq(key).
		StatusEq(string(emailfilter.StatusPending)).
		UpdateAll(ctx, s.ex, m)
}

func (s pgTables) expireDue(ctx context.Context, now time.Time, limit int) ([]emailfilter.FilteredMessage, error) {
	due, err := filteredmessage.New().
		StatusEq(string(emailfilter.StatusPending)).
		ExpiresAtLte(now).
		Order(filteredmessage.ExpiresAt.Asc()).
		Limit(int64(limit)).
		List(ctx, s.ex)
	if err != nil || len(due) == 0 {
		return nil, err
	}
	keys := make([][16]byte, len(due))
	for i, r := range due {
		keys[i] = r.ID
	}

	m := filteredmessage.MutateKey([16]byte{})
	m.SetStatus(string(emailfilter.StatusExpired))
	if _, err := filteredmessage.New().
		StatusEq(string(emailfilter.StatusPending)).
		IDIn(keys...).
		UpdateAll(ctx, s.ex, m); err != nil {
		return nil, err
	}

	expired, err := filteredmessage.New().
		StatusEq(string(emailfilter.StatusExpired)).
		IDIn(keys...).
		Limit(int64(len(keys))).
		List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	return pgFilteredList(expired)
}

// pruneFiltered is "over, and decided before the cutoff". Over is a terminal
// status, or an action that was never a hold. Decided is the first of
// reviewed_at, expires_at and created_at that is set, spelled out as the three
// cases that choice can take, since a predicate here cannot coalesce.
func (s pgTables) pruneFiltered(ctx context.Context, before time.Time) (int64, error) {
	over := []filteredmessage.Pred{
		filteredmessage.Status.In(
			string(emailfilter.StatusReleased),
			string(emailfilter.StatusRejected),
			string(emailfilter.StatusExpired),
		),
		filteredmessage.Action.NotEq(string(emailfilter.ActionHold)),
	}
	decided := [][]filteredmessage.Pred{
		{filteredmessage.ReviewedAt.Lt(before)},
		{filteredmessage.ReviewedAt.IsNull(), filteredmessage.ExpiresAt.Lt(before)},
		{filteredmessage.ReviewedAt.IsNull(), filteredmessage.ExpiresAt.IsNull(), filteredmessage.CreatedAt.Lt(before)},
	}
	// One statement per kind of "over": the two together hold more
	// predicates than one generated query does.
	var removed int64
	for _, o := range over {
		groups := make([]filteredmessage.Grp, len(decided))
		for i, d := range decided {
			groups[i] = filteredmessage.And(d...)
		}
		n, err := filteredmessage.New().Where(o).AnyOf(groups...).DeleteAll(ctx, s.ex)
		removed += n
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// pgOptionalID reads an optional uuid: empty is absent, anything else must
// be a uuid.
func pgOptionalID(v string) ([16]byte, bool, error) {
	if v == "" {
		return [16]byte{}, false, nil
	}
	id, err := ids.Parse(v)
	return id, err == nil, err
}

func pgFilteredList(rows []filteredmessage.Row) ([]emailfilter.FilteredMessage, error) {
	out := make([]emailfilter.FilteredMessage, 0, len(rows))
	for _, r := range rows {
		m, err := pgFilteredFromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, nil
}

func pgFilteredFromRow(r filteredmessage.Row) (*emailfilter.FilteredMessage, error) {
	m := &emailfilter.FilteredMessage{
		ID:              ids.String(r.ID),
		TenantID:        ids.String(r.TenantID),
		Direction:       emailfilter.Direction(r.Direction),
		RuleName:        r.RuleName,
		Action:          emailfilter.Action(r.Action),
		Status:          emailfilter.Status(r.Status),
		From:            r.FromAddress,
		Subject:         r.Subject,
		SizeBytes:       r.SizeBytes,
		AttachmentCount: int(r.AttachmentCount),
		PayloadRef:      r.PayloadRef.V,
		ReviewedBy:      r.ReviewedBy.V,
		ReviewNote:      r.ReviewNote.V,
		CreatedAt:       r.CreatedAt,
	}
	if r.RuleID.Valid {
		m.RuleID = ids.String(r.RuleID.V)
	}
	if r.MessageID.Valid {
		m.MessageID = ids.String(r.MessageID.V)
	}
	if r.ProviderID.Valid {
		m.ProviderID = ids.String(r.ProviderID.V)
	}
	if r.ReviewedAt.Valid {
		at := r.ReviewedAt.V
		m.ReviewedAt = &at
	}
	if r.ExpiresAt.Valid {
		at := r.ExpiresAt.V
		m.ExpiresAt = &at
	}

	if err := json.Unmarshal(r.Recipients, &m.Recipients); err != nil {
		return nil, fmt.Errorf("filtered message %s has unreadable recipients: %w", m.ID, err)
	}
	if r.AttachmentNames.Valid && len(r.AttachmentNames.V) > 0 {
		if err := json.Unmarshal(r.AttachmentNames.V, &m.AttachmentNames); err != nil {
			return nil, fmt.Errorf("filtered message %s has unreadable attachment names: %w", m.ID, err)
		}
	}
	if err := json.Unmarshal(r.Matched, &m.Matched); err != nil {
		return nil, fmt.Errorf("filtered message %s has unreadable match record: %w", m.ID, err)
	}
	return m, nil
}
