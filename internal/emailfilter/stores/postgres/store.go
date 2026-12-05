// Package postgres stores filter rules and the queue of what they held.
//
// The statements are storm's, in tables_pg.go and its generated SQLite twin;
// this file and quarantine.go hold the policy around them.
package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/gsoultan/panmail/internal/emailfilter"
	"github.com/gsoultan/panmail/pkg/cache"
	"github.com/gsoultan/panmail/pkg/db"
)

const (
	// enabledRulesTTL is how long a tenant's compiled rules are reused before
	// they are read again. Writes through this instance take effect at once;
	// this is how stale another instance's edit can be, so it is short.
	enabledRulesTTL = 10 * time.Second

	// enabledRulesMaxEntries bounds the cache: one entry per tenant and
	// direction that has sent or received mail within the TTL.
	enabledRulesMaxEntries = 8192
)

type ruleStore struct {
	conn db.Connection

	// enabled caches Enabled: a tenant's enabled rules for one direction,
	// validated and with their patterns compiled.
	//
	// Enabled runs for every message sent and every message received, and
	// without this each call was a round trip plus a fresh regexp.Compile of
	// every pattern in every rule -- 2,602 allocations and about half a
	// millisecond of CPU for twenty rules of two patterns, on every message,
	// for rules that change a few times a month. The compiled rules are
	// read-only once built, so callers share them.
	enabled *cache.TTLCache[[]emailfilter.Rule]

	// generation is bumped by every write, under mu. A read that started
	// before a write must not cache what it read once the write has
	// invalidated the cache, or the edit would be undone for a TTL.
	mu         sync.Mutex
	generation uint64
}

// NewRuleStore stores the rules a tenant configures.
func NewRuleStore(conn db.Connection) emailfilter.RuleRepository {
	return &ruleStore{
		conn:    conn,
		enabled: cache.NewWithLimit[[]emailfilter.Rule](enabledRulesTTL, enabledRulesMaxEntries),
	}
}

func enabledKey(tenantID string, direction emailfilter.Direction) string {
	return tenantID + "|" + string(direction)
}

// invalidate drops a tenant's cached rules after a write. Both directions,
// because an update can move a rule from one to the other.
func (s *ruleStore) invalidate(tenantID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	s.enabled.Delete(enabledKey(tenantID, emailfilter.DirectionInbound))
	s.enabled.Delete(enabledKey(tenantID, emailfilter.DirectionOutbound))
}

// ---------------------------------------------------------------- rules

func (s *ruleStore) Create(ctx context.Context, r *emailfilter.Rule) error {
	// Validated here as well as at the service, because a rule that reaches
	// the table unvalidated is a rule whose patterns never compile — and a
	// pattern that never compiles is a condition that silently never matches.
	if err := r.Validate(); err != nil {
		return err
	}
	t, err := tablesOf(s.conn)
	if err != nil {
		return err
	}
	enc, err := marshalConditions(r)
	if err != nil {
		return err
	}
	err = t.createRule(ctx, r, enc, time.Now().UTC())
	s.invalidate(r.TenantID)
	return err
}

func (s *ruleStore) Update(ctx context.Context, r *emailfilter.Rule) error {
	if err := r.Validate(); err != nil {
		return err
	}
	t, err := tablesOf(s.conn)
	if err != nil {
		return err
	}
	enc, err := marshalConditions(r)
	if err != nil {
		return err
	}
	affected, err := t.updateRule(ctx, r, enc, time.Now().UTC())
	s.invalidate(r.TenantID)
	if err != nil {
		return err
	}
	return mustAffectOne(affected)
}

func (s *ruleStore) Delete(ctx context.Context, tenantID, id string) error {
	t, err := tablesOf(s.conn)
	if err != nil {
		return err
	}
	affected, err := t.deleteRule(ctx, tenantID, id)
	s.invalidate(tenantID)
	if err != nil {
		return err
	}
	return mustAffectOne(affected)
}

func (s *ruleStore) Get(ctx context.Context, tenantID, id string) (*emailfilter.Rule, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	rule, err := t.getRule(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if rule == nil {
		return nil, emailfilter.ErrNotFound
	}
	return rule, nil
}

// List returns a tenant's rules ordered by direction, priority and name.
func (s *ruleStore) List(ctx context.Context, tenantID string) ([]emailfilter.Rule, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	return t.listRules(ctx, tenantID)
}

// Enabled is the read the send path performs on every message, which is why it
// is indexed, why it asks the database for the ordering rather than sorting in
// Go, and why its result is cached -- see ruleStore.enabled.
//
// The returned rules are shared with other callers and must not be modified.
func (s *ruleStore) Enabled(ctx context.Context, tenantID string, direction emailfilter.Direction) ([]emailfilter.Rule, error) {
	key := enabledKey(tenantID, direction)
	if rules, ok := s.enabled.Get(key); ok {
		return rules, nil
	}

	s.mu.Lock()
	generation := s.generation
	s.mu.Unlock()

	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	rules, err := t.enabledRules(ctx, tenantID, direction)
	if err != nil {
		return nil, err
	}

	// Compiled here, once per fill, and only here: this is the read whose
	// rules are evaluated. Validate is what compiles the patterns, so a rule
	// handed to the evaluator without it would never match a regex
	// condition. A rule stored invalid fails the read rather than being
	// skipped -- a filter that silently drops a rule fails open.
	for i := range rules {
		if err := rules[i].Validate(); err != nil {
			return nil, fmt.Errorf("rule %s is stored invalid: %w", rules[i].ID, err)
		}
	}

	s.mu.Lock()
	if s.generation == generation {
		s.enabled.Put(key, rules)
	}
	s.mu.Unlock()
	return rules, nil
}

// decodeRule reads the JSON columns of a stored rule.
//
// Not validated here. Get and List feed the management UI, which shows a
// rule and never evaluates it, so compiling its patterns would be work thrown
// away -- and a rule stored invalid has to be listable to be fixed. Enabled,
// the read that is evaluated, validates and compiles.
func decodeRule(rule *emailfilter.Rule, conditions []byte, exceptions []byte) error {
	if err := json.Unmarshal(conditions, &rule.Conditions); err != nil {
		return fmt.Errorf("rule %s has unreadable conditions: %w", rule.ID, err)
	}
	if len(exceptions) > 0 {
		if err := json.Unmarshal(exceptions, &rule.Exceptions); err != nil {
			return fmt.Errorf("rule %s has unreadable exceptions: %w", rule.ID, err)
		}
	}
	return nil
}

// encodedRule is a rule's JSON columns. Exceptions are optional: none is
// stored as NULL.
type encodedRule struct {
	conditions    string
	exceptions    string
	hasExceptions bool
}

func marshalConditions(r *emailfilter.Rule) (encodedRule, error) {
	encoded, err := json.Marshal(r.Conditions)
	if err != nil {
		return encodedRule{}, fmt.Errorf("encoding conditions: %w", err)
	}
	if len(r.Exceptions) == 0 {
		return encodedRule{conditions: string(encoded)}, nil
	}
	encodedExceptions, err := json.Marshal(r.Exceptions)
	if err != nil {
		return encodedRule{}, fmt.Errorf("encoding exceptions: %w", err)
	}
	return encodedRule{conditions: string(encoded), exceptions: string(encodedExceptions), hasExceptions: true}, nil
}

func mustAffectOne(affected int64) error {
	if affected == 0 {
		return emailfilter.ErrNotFound
	}
	return nil
}
