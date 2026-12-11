package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/repositories"
	"github.com/gsoultan/panmail/internal/push/stats"
	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/pkg/secrets"
)

func testKeyring(t *testing.T) *secrets.Keyring {
	t.Helper()
	key, err := secrets.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	return ring
}

var now = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

func provider(tenant, name string) *entities.Provider {
	return &entities.Provider{
		ID: storetest.ID(tenant + name), TenantID: tenant, Name: name,
		ServiceAccountJSON: `{"type":"service_account","secret":"s3cret"}`,
		ProjectID:          "demo", ClientEmail: "a@demo", KeyID: "k", AndroidPriority: "high",
		CreatedAt: now, UpdatedAt: now,
	}
}

func TestProvidersAreSealedAndStayInTheirTenant(t *testing.T) {
	ctx := context.Background()
	conn := storetest.NewConnection(t)
	s := NewStore(conn, testKeyring(t))

	p := provider(storetest.TenantA, "android")
	if err := s.CreateProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProvider(ctx, provider(storetest.TenantA, "android")); !errors.Is(err, repositories.ErrProviderNameTaken) {
		t.Errorf("duplicate name: %v", err)
	}
	var stored string
	if err := conn.GetDB().QueryRow("SELECT credentials FROM push_providers WHERE name = $1", "android").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == p.ServiceAccountJSON || stored == "" {
		t.Errorf("credentials stored as %q, want ciphertext", stored)
	}

	got, err := s.GetProvider(ctx, storetest.TenantA, p.ID, false)
	if err != nil || got == nil || got.ServiceAccountJSON != "" || got.ProjectID != "demo" {
		t.Fatalf("GetProvider without secret = %+v, %v", got, err)
	}
	got, err = s.ProviderByID(ctx, p.ID)
	if err != nil || got.ServiceAccountJSON != p.ServiceAccountJSON {
		t.Fatalf("ProviderByID = %+v, %v", got, err)
	}
	if other, err := s.GetProvider(ctx, storetest.TenantB, p.ID, true); err != nil || other != nil {
		t.Errorf("tenant B sees %+v, %v", other, err)
	}

	// An update without a secret keeps the stored one.
	upd := *p
	upd.ServiceAccountJSON = ""
	upd.Name = "android-prod"
	if err := s.UpdateProvider(ctx, &upd); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ProviderByID(ctx, p.ID)
	if got.Name != "android-prod" || got.ServiceAccountJSON != p.ServiceAccountJSON {
		t.Errorf("after update %+v", got)
	}

	if err := s.SetProviderHealth(ctx, p.ID, entities.HealthUnhealthy, now, "bad key"); err != nil {
		t.Fatal(err)
	}
	bad, err := s.UnhealthyProviders(ctx)
	if err != nil || len(bad) != 1 || bad[0].HealthNote != "bad key" || bad[0].ServiceAccountJSON == "" {
		t.Errorf("UnhealthyProviders = %+v, %v", bad, err)
	}

	if n, err := s.(*store).RotateSecrets(ctx); err != nil || n != 0 {
		t.Errorf("RotateSecrets = %d, %v", n, err)
	}
	if ok, err := s.DeleteProvider(ctx, storetest.TenantB, p.ID); ok || err != nil {
		t.Errorf("tenant B deleted it: %v %v", ok, err)
	}
	if ok, err := s.DeleteProvider(ctx, storetest.TenantA, p.ID); !ok || err != nil {
		t.Errorf("DeleteProvider = %v %v", ok, err)
	}
}

func TestNoKeyringRefusesToStoreASecret(t *testing.T) {
	s := NewStore(storetest.NewConnection(t), nil)
	if err := s.CreateProvider(context.Background(), provider(storetest.TenantA, "x")); !errors.Is(err, ErrNoEncryptionKey) {
		t.Errorf("err = %v", err)
	}
}

func message(tenant, key string, targets ...string) (*entities.Message, []*entities.Delivery) {
	m := &entities.Message{
		ID: storetest.ID(tenant + key), TenantID: tenant, ProviderID: storetest.ID("prov"),
		IdempotencyKey: key, RequestHash: "h", TargetKind: entities.TargetToken,
		Payload: []byte(`{"notification":{"title":"hi"}}`), Metadata: map[string]string{"k": "v"}, CreatedAt: now,
	}
	var ds []*entities.Delivery
	for i, t := range targets {
		ds = append(ds, &entities.Delivery{
			ID: storetest.ID(m.ID + t), TenantID: tenant, MessageID: m.ID, ProviderID: m.ProviderID,
			TargetKind: entities.TargetToken, Target: t, TargetHash: entities.HashTarget(t),
			TargetDisplay: t, Platform: entities.PlatformAndroid, Outcome: entities.OutcomeQueued,
			NextAttemptAt: now, CreatedAt: now.Add(time.Duration(i) * time.Millisecond), UpdatedAt: now,
		})
	}
	return m, ds
}

func TestQueueClaimFinishRequeue(t *testing.T) {
	ctx := context.Background()
	s := NewStore(storetest.NewConnection(t), nil)

	m, ds := message(storetest.TenantA, "k1", "tok-a", "tok-b", "tok-c")
	if err := s.CreateMessage(ctx, m, ds); err != nil {
		t.Fatal(err)
	}
	m2, ds2 := message(storetest.TenantA, "k1", "tok-z")
	m2.ID = storetest.ID("other")
	ds2[0].MessageID = m2.ID
	if err := s.CreateMessage(ctx, m2, ds2); !errors.Is(err, repositories.ErrIdempotencyKeyTaken) {
		t.Errorf("reused key: %v", err)
	}
	if got, _ := s.MessageByKey(ctx, storetest.TenantA, "k1"); got == nil || got.Metadata["k"] != "v" || string(got.Payload) != string(m.Payload) {
		t.Errorf("MessageByKey = %+v", got)
	}

	claimed, err := s.ClaimDue(ctx, now, time.Minute, 2)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("ClaimDue = %d, %v", len(claimed), err)
	}
	again, _ := s.ClaimDue(ctx, now, time.Minute, 10)
	if len(again) != 1 {
		t.Fatalf("second claim took %d, want only the unclaimed one", len(again))
	}
	// A lapsed claim is taken over, and the old holder can no longer finish.
	taken, _ := s.ClaimDue(ctx, now.Add(2*time.Minute), time.Minute, 10)
	if len(taken) != 3 {
		t.Fatalf("stale claims not retaken: %d", len(taken))
	}
	old := claimed[0]
	old.Outcome = entities.OutcomeAccepted
	if ok, err := s.Finish(ctx, old); ok || err != nil {
		t.Errorf("stale Finish = %v, %v", ok, err)
	}

	byID := map[string]*entities.Delivery{}
	for _, d := range taken {
		byID[d.Target] = d
	}
	a := byID["tok-a"]
	a.Outcome, a.Attempts, a.FCMMessageID, a.UpdatedAt = entities.OutcomeAccepted, 1, "projects/p/messages/1", now
	b := byID["tok-b"]
	b.Outcome, b.Attempts, b.ErrorCode = entities.OutcomeFailed, 6, entities.CodeUnavailable
	c := byID["tok-c"]
	c.Outcome, c.Attempts, c.NextAttemptAt = entities.OutcomeRetrying, 1, now.Add(time.Hour)
	for _, d := range []*entities.Delivery{a, b, c} {
		if ok, err := s.Finish(ctx, d); !ok || err != nil {
			t.Fatalf("Finish(%s) = %v, %v", d.Target, ok, err)
		}
	}
	if due, _ := s.ClaimDue(ctx, now.Add(3*time.Minute), time.Minute, 10); len(due) != 0 {
		t.Errorf("claimed %d not yet due", len(due))
	}
	if n, _ := s.CountPending(ctx, storetest.TenantA, nil); n != 1 {
		t.Errorf("pending = %d", n)
	}

	list, err := s.DeliveriesOf(ctx, storetest.TenantA, m.ID)
	if err != nil || len(list) != 3 {
		t.Fatalf("DeliveriesOf = %d, %v", len(list), err)
	}
	for _, d := range list {
		if d.Outcome == entities.OutcomeAccepted && d.Target != "" {
			t.Error("an accepted delivery kept its token")
		}
		if d.Outcome == entities.OutcomeFailed && d.Target != "tok-b" {
			t.Error("a retryable failure lost its token")
		}
	}

	if n, err := s.Requeue(ctx, storetest.TenantB, []string{b.ID}, now); n != 0 || err != nil {
		t.Errorf("tenant B requeued: %d %v", n, err)
	}
	if n, err := s.Requeue(ctx, storetest.TenantA, []string{a.ID, b.ID}, now); n != 1 || err != nil {
		t.Errorf("Requeue = %d, %v; want only the failed one", n, err)
	}

	// Paging, newest first.
	page1, err := s.ListDeliveries(ctx, storetest.TenantA, entities.Filter{PageSize: 2})
	if err != nil || len(page1) != 2 || page1[0].Target != "" && page1[0].CreatedAt.Before(page1[1].CreatedAt) {
		t.Fatalf("page 1 = %+v, %v", page1, err)
	}
	last := page1[1]
	page2, _ := s.ListDeliveries(ctx, storetest.TenantA, entities.Filter{PageSize: 2, AfterCreatedAt: last.CreatedAt.UnixMilli(), AfterID: last.ID})
	if len(page2) != 1 {
		t.Errorf("page 2 has %d", len(page2))
	}
	h := entities.HashTarget("tok-c")
	if byTok, _ := s.ListDeliveries(ctx, storetest.TenantA, entities.Filter{PageSize: 10, TargetHash: &h, Outcomes: []entities.Outcome{entities.OutcomeRetrying}}); len(byTok) != 1 {
		t.Errorf("filter by token found %d", len(byTok))
	}
	if other, _ := s.ListDeliveries(ctx, storetest.TenantB, entities.Filter{PageSize: 10}); len(other) != 0 {
		t.Errorf("tenant B sees %d deliveries", len(other))
	}
}

func TestInvalidTokensStatsAndPrune(t *testing.T) {
	ctx := context.Background()
	s := NewStore(storetest.NewConnection(t), nil)
	h := entities.HashTarget("dead")
	tok := &entities.InvalidToken{TenantID: storetest.TenantA, TokenHash: h, ProviderID: storetest.ID("prov"),
		Reason: entities.CodeUnregistered, FirstSeen: now, ExpiresAt: now.Add(time.Hour)}
	if err := s.AddInvalidToken(ctx, tok); err != nil {
		t.Fatal(err)
	}
	later := *tok
	later.FirstSeen, later.ExpiresAt = now.Add(time.Minute), now.Add(48*time.Hour)
	if err := s.AddInvalidToken(ctx, &later); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListInvalidTokens(ctx, storetest.TenantA, now, 10, nil)
	if err != nil || len(list) != 1 || !list[0].FirstSeen.Equal(now) || !list[0].ExpiresAt.Equal(later.ExpiresAt) {
		t.Fatalf("ListInvalidTokens = %+v, %v", list, err)
	}
	if yes, _ := s.IsInvalidToken(ctx, storetest.TenantA, h, now); !yes {
		t.Error("not found")
	}
	if yes, _ := s.IsInvalidToken(ctx, storetest.TenantB, h, now); yes {
		t.Error("tenant B sees tenant A's dead token")
	}
	if hs, _ := s.InvalidTokenHashes(ctx, now); len(hs) != 1 || hs[0] != h {
		t.Errorf("hashes %v", hs)
	}

	rows := []stats.Row{
		{TenantID: storetest.TenantA, ProviderID: storetest.ID("prov"), Day: "2026-12-11", Outcome: entities.OutcomeAccepted, Count: 5},
		{TenantID: storetest.TenantA, ProviderID: storetest.ID("prov"), Day: "2026-12-11", Outcome: entities.OutcomeInvalidToken, ErrorCode: entities.CodeUnregistered, Count: 2},
	}
	if err := s.AddDailyStats(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if err := s.AddDailyStats(ctx, rows[:1]); err != nil {
		t.Fatal(err)
	}
	got, err := s.DailyStats(ctx, storetest.TenantA, nil, "2026-12-01", "2026-12-31")
	if err != nil || len(got) != 2 {
		t.Fatalf("DailyStats = %+v, %v", got, err)
	}
	for _, r := range got {
		if r.Outcome == entities.OutcomeAccepted && r.Count != 10 {
			t.Errorf("accepted count %d, want 10 (upsert adds)", r.Count)
		}
	}

	m, ds := message(storetest.TenantA, "old", "t1")
	ds[0].Outcome = entities.OutcomeAccepted
	if err := s.CreateMessage(ctx, m, ds); err != nil {
		t.Fatal(err)
	}
	n, err := s.Prune(ctx, now.Add(time.Hour), now.Add(time.Hour), now.Add(72*time.Hour), "2027-01-01")
	if err != nil || n < 4 {
		t.Errorf("Prune = %d, %v", n, err)
	}
	if got, _ := s.GetMessage(ctx, storetest.TenantA, m.ID); got != nil {
		t.Error("message with no deliveries left was kept")
	}
	if ok, _ := s.DeleteInvalidToken(ctx, storetest.TenantA, h); ok {
		t.Error("expired token survived the prune")
	}
}
