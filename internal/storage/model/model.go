// Package model is panmail's relational schema, declared for storm.
//
// storm generates the typed data-access packages under internal/storage/pg
// (PostgreSQL) and internal/storage/lite (SQLite) from these structs. They
// describe the schema internal/migrate creates; they do not create it. The
// SQL migrations stay the schema of record, and TestModelMatchesMigrations
// fails when the two disagree.
//
// It started as the output of `storm import` against a freshly migrated
// PostgreSQL database. Regenerate with `make storm` after changing it.
package model

import (
	"time"

	"github.com/gsoultan/storm/v2"
)

// APIKey is table api_keys.
//
// The table name is not what storm would derive from the type, so it is
// set explicitly in Schema — otherwise the first diff would rename it.
type APIKey struct {
	ID         [16]byte
	Tenant     Tenant
	Name       string
	KeyHash    string
	Prefix     string
	LastUsedAt *time.Time
	ExpiresAt  *time.Time
	IsEnabled  bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
	Scopes     *string
}

func (m *APIKey) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Name("api_keys")
	t.Col(&m.Tenant).ConstraintName("api_keys_tenant_id_fkey")
	t.Col(&m.Prefix).Size(10)
	t.Col(&m.IsEnabled).Default("true")
	t.Index(&m.KeyHash).Named("idx_api_keys_key_hash")
	t.Index(&m.Tenant).Named("idx_api_keys_tenant_id")
}

// EmailEventCounter is table email_event_counters.
type EmailEventCounter struct {
	TenantID [16]byte
	Type     string
	Count    int64
}

func (m *EmailEventCounter) Schema(t *storm.Table) {
	t.PrimaryKey(&m.TenantID, &m.Type)
	t.Col(&m.Count).Default("0")
}

// EmailEventTimeseries is table email_event_timeseries.
type EmailEventTimeseries struct {
	TenantID    [16]byte
	Granularity string
	Bucket      string
	Type        string
	Count       int64
}

func (m *EmailEventTimeseries) Schema(t *storm.Table) {
	t.Name("email_event_timeseries")
	t.PrimaryKey(&m.TenantID, &m.Granularity, &m.Bucket, &m.Type)
	t.Col(&m.Count).Default("0")
	t.Index(&m.TenantID, &m.Granularity, &m.Bucket).Named("idx_email_event_timeseries_range")
}

// EmailEvent is table email_events.
type EmailEvent struct {
	ID           [16]byte
	TenantID     [16]byte
	ProviderID   *[16]byte
	ProviderName *string
	MessageID    [16]byte
	Type         string
	Recipient    string
	Subject      *string
	Timestamp    time.Time
	Metadata     *string
	ErrorMessage *string
}

func (m *EmailEvent) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Recipient).Size(320)
	t.Index(&m.MessageID).Named("idx_email_events_message")
	t.Index(&m.TenantID, storm.Desc(&m.Timestamp)).Named("idx_email_events_tenant_ts")
}

// Aggregates declares the per-type count the dashboard's windowed figures
// read: one GROUP BY in the database rather than every event pulled back.
func (m *EmailEvent) Aggregates(a *storm.Aggregates) {
	byType := a.Named("ByType")
	byType.By(&m.Type)
	byType.Count("Events")
}

// EmailMessage is table email_messages.
type EmailMessage struct {
	ID           [16]byte
	TenantID     [16]byte
	ProviderID   *[16]byte
	FromAddress  string
	ToAddresses  *string
	CcAddresses  *string
	BccAddresses *string
	Subject      *string
	BodyHtml     *string
	BodyText     *string
	Attachments  *string
	CreatedAt    time.Time
}

func (m *EmailMessage) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.FromAddress).Size(320)
	t.Index(&m.TenantID, storm.Desc(&m.CreatedAt)).Named("idx_email_messages_tenant_created")
}

// EmailProvider is table email_providers.
type EmailProvider struct {
	ID                [16]byte
	Tenant            Tenant
	Name              string
	Type              int32
	Config            string
	AllowedSenders    *storm.JSON
	CreatedAt         time.Time
	UpdatedAt         time.Time
	WebhookSecret     *string
	SendRatePerMinute int32
	SendBurst         int32
}

func (m *EmailProvider) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Tenant).ConstraintName("email_providers_tenant_id_fkey")
	t.Col(&m.SendRatePerMinute).Default("0")
	t.Col(&m.SendBurst).Default("0")
	t.UniqueNamed("email_providers_tenant_id_name_key", &m.Tenant, &m.Name)
	t.Index(&m.Tenant, &m.Name).Unique().Named("idx_email_providers_tenant_name")
}

// FilterRule is table filter_rules.
type FilterRule struct {
	ID         [16]byte
	TenantID   [16]byte
	Name       string
	Direction  string
	Action     string
	Priority   int32
	Enabled    bool
	Conditions storm.JSON
	Exceptions *storm.JSON
	Tag        *string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (m *FilterRule) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Priority).Default("100")
	t.Col(&m.Enabled).Default("true")
	t.Index(&m.TenantID, &m.Direction, &m.Enabled, &m.Priority).Named("idx_filter_rules_evaluation")
}

// FilteredMessage is table filtered_messages.
type FilteredMessage struct {
	ID              [16]byte
	TenantID        [16]byte
	Direction       string
	RuleID          *[16]byte
	RuleName        string
	Action          string
	Status          string
	MessageID       *[16]byte
	ProviderID      *[16]byte
	FromAddress     string
	Recipients      storm.JSON
	Subject         string
	SizeBytes       int64
	AttachmentCount int32
	AttachmentNames *storm.JSON
	Matched         storm.JSON
	PayloadRef      *string
	ReviewedBy      *string
	ReviewedAt      *time.Time
	ReviewNote      *string
	CreatedAt       time.Time
	ExpiresAt       *time.Time
}

func (m *FilteredMessage) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Status).Default("'PENDING'::text")
	t.Col(&m.Subject).Default("''::text")
	t.Col(&m.SizeBytes).Default("0")
	t.Col(&m.AttachmentCount).Default("0")
	t.Index(&m.ExpiresAt).Named("idx_filtered_messages_expiry")
	t.Index(&m.MessageID).Named("idx_filtered_messages_message_id")
	t.Index(&m.TenantID, &m.Status, &m.CreatedAt).Named("idx_filtered_messages_queue")
}

// InboundReceipt is table inbound_receipts.
type InboundReceipt struct {
	TenantID   [16]byte
	ProviderID [16]byte
	DedupeKey  string
	State      string
	ClaimToken [16]byte
	ClaimedAt  int64
	CreatedAt  int64
}

func (m *InboundReceipt) Schema(t *storm.Table) {
	t.PrimaryKey(&m.TenantID, &m.ProviderID, &m.DedupeKey)
	t.Index(&m.CreatedAt).Named("idx_inbound_receipts_created_at")
}

// Outbox is table outbox.
//
// The table name is not what storm would derive from the type, so it is
// set explicitly in Schema — otherwise the first diff would rename it.
type Outbox struct {
	ID           [16]byte
	Tenant       Tenant
	Request      storm.JSON
	Status       string
	RetryCount   int32
	NextRetryAt  time.Time
	LastError    *string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	ClaimToken   *[16]byte
	ClaimedUntil *time.Time
}

func (m *Outbox) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Name("outbox")
	t.Col(&m.Tenant).ConstraintName("outbox_tenant_id_fkey")
	t.Col(&m.Status).Size(20).Default("'PENDING'::character varying")
	t.Col(&m.RetryCount).Default("0")
	t.Index(&m.ClaimToken).Named("idx_outbox_claim_token")
	t.Index(&m.CreatedAt).Where("(status)::text = ANY ((ARRAY['PENDING'::character varying, 'DEFERRED'::character varying, 'SENDING'::character varying])::text[])").Named("idx_outbox_claimable")
	t.Index(&m.Status, &m.NextRetryAt).Named("idx_outbox_status_next_retry")
	t.Index(&m.Tenant).Named("idx_outbox_tenant_id")
}

// SendIdempotencyKey is table send_idempotency_keys.
type SendIdempotencyKey struct {
	TenantID       [16]byte
	IdempotencyKey string
	RequestHash    string
	MessageID      [16]byte
	CreatedAt      time.Time
}

func (m *SendIdempotencyKey) Schema(t *storm.Table) {
	t.PrimaryKey(&m.TenantID, &m.IdempotencyKey)
	t.Col(&m.IdempotencyKey).Size(255)
	t.Col(&m.RequestHash).Size(64)
	t.Index(&m.CreatedAt).Named("idx_send_idempotency_keys_created_at")
}

// SentCopyJob is table sent_copy_jobs.
type SentCopyJob struct {
	ID            [16]byte
	Tenant        Tenant
	MessageID     [16]byte
	Request       storm.JSON
	Attempts      int32
	NextAttemptAt int64
	ClaimToken    string
	ClaimedAt     int64
	LastError     string
	CreatedAt     int64
}

func (m *SentCopyJob) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Tenant).ConstraintName("sent_copy_jobs_tenant_id_fkey")
	t.Col(&m.Tenant).OnDelete(storm.Cascade)
	t.Col(&m.Tenant).NoIndex()
	t.Col(&m.Attempts).Default("0")
	t.Col(&m.ClaimToken).Default("''::text")
	t.Col(&m.ClaimedAt).Default("0")
	t.Col(&m.LastError).Default("''::text")
	t.Index(&m.NextAttemptAt).Named("idx_sent_copy_jobs_next_attempt_at")
}

// SentCopyMailbox is table sent_copy_mailboxes.
type SentCopyMailbox struct {
	Tenant    Tenant
	Address   string
	Username  string
	Password  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (m *SentCopyMailbox) Schema(t *storm.Table) {
	t.PrimaryKey(&m.Tenant, &m.Address)
	t.Col(&m.Tenant).ConstraintName("sent_copy_mailboxes_tenant_id_fkey")
	t.Col(&m.Tenant).OnDelete(storm.Cascade)
	t.Col(&m.Username).Default("''::text")
	t.Col(&m.Password).Default("''::text")
	// Set once, when the row is first written: an upsert keeps it.
	t.Col(&m.CreatedAt).Immutable()
}

// SentCopySetting is table sent_copy_settings.
type SentCopySetting struct {
	Tenant          Tenant
	Mode            string
	ImapHost        string
	ImapPort        int32
	ImapUseSsl      bool
	SentFolder      string
	MasterUsername  string
	MasterPassword  string
	MasterSeparator string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func (m *SentCopySetting) Schema(t *storm.Table) {
	t.PrimaryKey(&m.Tenant)
	t.Col(&m.Tenant).ConstraintName("sent_copy_settings_tenant_id_fkey")
	t.Col(&m.Tenant).OnDelete(storm.Cascade)
	t.Col(&m.Mode).Default("'none'::text")
	t.Col(&m.ImapHost).Default("''::text")
	t.Col(&m.ImapPort).Default("0")
	t.Col(&m.ImapUseSsl).Default("true")
	t.Col(&m.SentFolder).Default("''::text")
	t.Col(&m.MasterUsername).Default("''::text")
	t.Col(&m.MasterPassword).Default("''::text")
	t.Col(&m.MasterSeparator).Default("''::text")
	// Set once, when the row is first written: an upsert keeps it.
	t.Col(&m.CreatedAt).Immutable()
}

// SmtpSubmission is table smtp_submission.
//
// The table name is not what storm would derive from the type, so it is
// set explicitly in Schema — otherwise the first diff would rename it.
type SmtpSubmission struct {
	ID                int32
	Enabled           bool
	BindScope         string
	Port              int32
	TlsCertificate    string
	TlsPrivateKey     string
	AllowInsecureAuth bool
	UpdatedAt         time.Time
}

func (m *SmtpSubmission) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Name("smtp_submission")
	t.Col(&m.Enabled).Default("false")
	t.Col(&m.BindScope).Default("'loopback'::text")
	t.Col(&m.Port).Default("587")
	t.Col(&m.TlsCertificate).Default("''::text")
	t.Col(&m.TlsPrivateKey).Default("''::text")
	t.Col(&m.AllowInsecureAuth).Default("false")
	t.CheckNamed("smtp_submission_id_check", "id = 1")
}

// Suppression is table suppressions.
type Suppression struct {
	ID        [16]byte
	Tenant    Tenant
	Email     string
	Reason    *string
	CreatedAt time.Time
}

func (m *Suppression) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Tenant).ConstraintName("suppressions_tenant_id_fkey")
	t.Col(&m.Email).Size(255)
	t.UniqueNamed("suppressions_tenant_id_email_key", &m.Tenant, &m.Email)
	t.Index(&m.Tenant).Named("idx_suppressions_tenant_id")
}

// SystemSetting is table system_settings.
type SystemSetting struct {
	ID                      int32
	BaseURL                 string
	RetryPattern            *storm.JSON
	LogRetentionDays        *int32
	WebhookRetentionDays    *int32
	MessageRetentionDays    int32
	OutboxRetentionDays     int32
	AppLogRetentionDays     int32
	InboundRetentionDays    int32
	ArchiveRetentionDays    int32
	QuarantineRetentionDays int32
	UpdatedAt               time.Time
	ContentRedaction        *string
	AnalyticsRetentionDays  int32
	UpdateMode              *string
}

func (m *SystemSetting) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.BaseURL).Default("''::text")
	t.Col(&m.MessageRetentionDays).Default("0")
	t.Col(&m.OutboxRetentionDays).Default("0")
	t.Col(&m.AppLogRetentionDays).Default("0")
	t.Col(&m.InboundRetentionDays).Default("0")
	t.Col(&m.ArchiveRetentionDays).Default("0")
	t.Col(&m.QuarantineRetentionDays).Default("0")
	t.Col(&m.AnalyticsRetentionDays).Default("0")
	t.CheckNamed("system_settings_id_check", "id = 1")
}

// Template is table templates.
type Template struct {
	ID        [16]byte
	Tenant    Tenant
	Name      string
	Subject   string
	BodyHtml  string
	BodyText  string
	Design    *string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (m *Template) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Tenant).ConstraintName("templates_tenant_id_fkey")
	t.Index(&m.Tenant).Named("idx_templates_tenant_id")
	t.Index(&m.Tenant, &m.Name).Unique().Named("idx_templates_tenant_name")
}

// Tenant is table tenants.
type Tenant struct {
	ID                [16]byte
	Name              string
	RetryPattern      *storm.JSON
	CreatedAt         time.Time
	UpdatedAt         time.Time
	SendRatePerMinute int32
	SendBurst         int32
}

func (m *Tenant) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.SendRatePerMinute).Default("0")
	t.Col(&m.SendBurst).Default("0")
	t.Index(&m.Name).Named("idx_tenants_name")
}

// UserTenant is table user_tenants.
type UserTenant struct {
	User      User
	Tenant    Tenant
	Role      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (m *UserTenant) Schema(t *storm.Table) {
	t.PrimaryKey(&m.User, &m.Tenant)
	// Guest members are memberships whose user is homed in another tenant,
	// which the tenant store counts as user_tenants NOT HAVING such a user.
	t.Probes(&m.User)
	// Assigning an existing membership again changes its role, not when it
	// began, so the upsert must leave created_at alone.
	t.Col(&m.CreatedAt).Immutable()
	t.Col(&m.User).ConstraintName("user_tenants_user_id_fkey")
	t.Col(&m.Tenant).ConstraintName("user_tenants_tenant_id_fkey")
	t.Col(&m.Role).Size(50).Default("'USER_ROLE_VIEWER'::character varying")
	t.Index(&m.Tenant).Named("idx_user_tenants_tenant_id")
}

// User is table users.
type User struct {
	ID               [16]byte
	Tenant           Tenant
	Email            string
	Password         string
	Name             string
	Role             string
	TwoFactorEnabled bool
	TwoFactorSecret  *string
	CreatedAt        time.Time
	UpdatedAt        time.Time

	// Memberships is a relation, not a column: the user_tenants rows naming
	// this user, which a tenant's user list joins through.
	Memberships []UserTenant
}

func (m *User) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Tenant).ConstraintName("users_tenant_id_fkey")
	t.Col(&m.Email).Size(255)
	t.Col(&m.Role).Size(50).Default("'USER_ROLE_VIEWER'::character varying")
	t.Col(&m.TwoFactorEnabled).Default("false")
	t.UniqueNamed("users_email_key", &m.Email)
	t.Index(&m.Tenant).Named("idx_users_tenant_id")
}

// WebhookDelivery is table webhook_deliveries.
type WebhookDelivery struct {
	ID            [16]byte
	TenantID      [16]byte
	WebhookID     [16]byte
	Event         string
	Payload       string
	Status        string
	AttemptCount  int32
	NextAttemptAt time.Time
	LastError     *string
	ClaimToken    *[16]byte
	ClaimedUntil  *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (m *WebhookDelivery) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Status).Default("'PENDING'::text")
	t.Col(&m.AttemptCount).Default("0")
	t.Index(&m.CreatedAt).Where("status = ANY (ARRAY['PENDING'::text, 'DEFERRED'::text, 'SENDING'::text])").Named("idx_webhook_deliveries_claimable")
	t.Index(&m.NextAttemptAt, &m.Status).Named("idx_webhook_deliveries_due")
	t.Index(&m.WebhookID, &m.CreatedAt).Where("status = ANY (ARRAY['PENDING'::text, 'DEFERRED'::text, 'SENDING'::text])").Named("idx_webhook_deliveries_subscription")
	t.Index(&m.TenantID).Named("idx_webhook_deliveries_tenant")
}

// Webhook is table webhooks.
type Webhook struct {
	ID        [16]byte
	Tenant    Tenant
	Name      string
	URL       string
	Events    storm.JSON
	Active    bool
	CreatedAt time.Time
	UpdatedAt time.Time
	Secret    string
}

func (m *Webhook) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Tenant).ConstraintName("webhooks_tenant_id_fkey")
	t.Col(&m.Active).Default("true")
	t.Col(&m.Secret).Default("''::text")
	t.Index(&m.Tenant).Named("idx_webhooks_tenant_id")
	t.Index(&m.Tenant, &m.Name).Unique().Named("idx_webhooks_tenant_name")
}

// All is what you pass to storm.Build.
func All() []any {
	return []any{
		&APIKey{},
		&EmailEventCounter{},
		&EmailEventTimeseries{},
		&EmailEvent{},
		&EmailMessage{},
		&EmailProvider{},
		&FilterRule{},
		&FilteredMessage{},
		&InboundReceipt{},
		&Outbox{},
		&SendIdempotencyKey{},
		&SentCopyJob{},
		&SentCopyMailbox{},
		&SentCopySetting{},
		&SmtpSubmission{},
		&Suppression{},
		&SystemSetting{},
		&Template{},
		&Tenant{},
		&UserTenant{},
		&User{},
		&WebhookDelivery{},
		&Webhook{},
	}
}

// PushProvider is table push_providers.
type PushProvider struct {
	ID                     [16]byte
	TenantID               [16]byte
	Name                   string
	Credentials            string
	ProjectID              string
	ClientEmail            string
	KeyID                  string
	AndroidPriority        string
	TtlSeconds             int32
	RateLimitPerSecond     int32
	UnhealthyAfterErrors   int32
	UnhealthyWindowSeconds int32
	Health                 int16
	HealthSince            int64
	HealthNote             string
	CreatedAt              int64
	UpdatedAt              int64
}

func (m *PushProvider) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.KeyID).Default("''::text")
	t.Col(&m.AndroidPriority).Default("'high'::text")
	t.Col(&m.TtlSeconds).Default("0")
	t.Col(&m.RateLimitPerSecond).Default("0")
	t.Col(&m.UnhealthyAfterErrors).Default("0")
	t.Col(&m.UnhealthyWindowSeconds).Default("0")
	t.Col(&m.Health).Default("1")
	t.Col(&m.HealthSince).Default("0")
	t.Col(&m.HealthNote).Default("''::text")
	t.UniqueNamed("push_providers_tenant_id_name_key", &m.TenantID, &m.Name)
}

// PushMessage is table push_messages.
type PushMessage struct {
	ID             [16]byte
	TenantID       [16]byte
	ProviderID     [16]byte
	IdempotencyKey string
	RequestHash    string
	RecipientID    string
	TargetKind     int16
	Payload        string
	Metadata       string
	CreatedAt      int64
}

func (m *PushMessage) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.RecipientID).Default("''::text")
	t.Col(&m.Metadata).Default("''::text")
	t.UniqueNamed("push_messages_tenant_id_idempotency_key_key", &m.TenantID, &m.IdempotencyKey)
	t.Index(&m.TenantID, &m.CreatedAt).Named("idx_push_messages_tenant_created")
}

// PushDelivery is table push_deliveries.
type PushDelivery struct {
	ID                  [16]byte
	TenantID            [16]byte
	MessageID           [16]byte
	ProviderID          [16]byte
	RecipientID         string
	TargetKind          int16
	Target              string
	TargetHash          [16]byte
	TargetDisplay       string
	Platform            int16
	Outcome             int16
	Attempts            int32
	NextAttemptAt       int64
	ClaimToken          string
	ClaimedAt           int64
	FcmMessageID        string
	HttpStatus          int16
	ErrorCode           int16
	ErrorText           string
	SkippedKnownInvalid bool
	CreatedAt           int64
	UpdatedAt           int64
}

func (m *PushDelivery) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Name("push_deliveries")
	t.Col(&m.RecipientID).Default("''::text")
	t.Col(&m.Target).Default("''::text")
	t.Col(&m.Platform).Default("0")
	t.Col(&m.Attempts).Default("0")
	t.Col(&m.NextAttemptAt).Default("0")
	t.Col(&m.ClaimToken).Default("''::text")
	t.Col(&m.ClaimedAt).Default("0")
	t.Col(&m.FcmMessageID).Default("''::text")
	t.Col(&m.HttpStatus).Default("0")
	t.Col(&m.ErrorCode).Default("0")
	t.Col(&m.ErrorText).Default("''::text")
	t.Col(&m.SkippedKnownInvalid).Default("false")
	t.Index(&m.Outcome, &m.NextAttemptAt).Named("idx_push_deliveries_due")
	t.Index(&m.TenantID, &m.CreatedAt).Named("idx_push_deliveries_tenant_created")
	t.Index(&m.MessageID).Named("idx_push_deliveries_message")
	t.Index(&m.TenantID, &m.TargetHash).Named("idx_push_deliveries_target")
}

// PushInvalidToken is table push_invalid_tokens.
type PushInvalidToken struct {
	TenantID   [16]byte
	TokenHash  [16]byte
	ProviderID [16]byte
	Reason     int16
	FirstSeen  int64
	ExpiresAt  int64
}

func (m *PushInvalidToken) Schema(t *storm.Table) {
	t.PrimaryKey(&m.TenantID, &m.TokenHash)
	t.Index(&m.ExpiresAt).Named("idx_push_invalid_tokens_expires")
}

// PushDailyStat is table push_daily_stats.
type PushDailyStat struct {
	TenantID   [16]byte
	ProviderID [16]byte
	Day        string
	Outcome    int16
	ErrorCode  int16
	Platform   int16
	Count      int64
}

func (m *PushDailyStat) Schema(t *storm.Table) {
	t.Name("push_daily_stats")
	t.PrimaryKey(&m.TenantID, &m.ProviderID, &m.Day, &m.Outcome, &m.ErrorCode, &m.Platform)
	t.Col(&m.Count).Default("0")
}

// WhatsappProvider is table whatsapp_providers.
type WhatsappProvider struct {
	ID                   [16]byte
	TenantID             [16]byte
	Name                 string
	ClientID             string
	Credentials          string
	BaseURL              string
	ChannelIntegrationID string
	PhoneNumber          string
	AccountName          string
	Cloud                bool
	RateLimitPerMinute   int32
	WebhookSecretHash    string
	WebhookBaseURL       string
	WebhookConnectedAt   int64
	Health               int16
	HealthSince          int64
	HealthNote           string
	CreatedAt            int64
	UpdatedAt            int64
	Kind                 int16
}

func (m *WhatsappProvider) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Kind).Default("1")
	t.Col(&m.BaseURL).Default("''::text")
	t.Col(&m.PhoneNumber).Default("''::text")
	t.Col(&m.AccountName).Default("''::text")
	t.Col(&m.Cloud).Default("false")
	t.Col(&m.RateLimitPerMinute).Default("0")
	t.Col(&m.WebhookSecretHash).Default("''::text")
	t.Col(&m.WebhookBaseURL).Default("''::text")
	t.Col(&m.WebhookConnectedAt).Default("0")
	t.Col(&m.Health).Default("1")
	t.Col(&m.HealthSince).Default("0")
	t.Col(&m.HealthNote).Default("''::text")
	t.UniqueNamed("whatsapp_providers_tenant_id_name_key", &m.TenantID, &m.Name)
}

// WhatsappTemplate is table whatsapp_templates.
type WhatsappTemplate struct {
	ProviderID [16]byte
	ID         string
	TenantID   [16]byte
	Name       string
	Language   string
	Category   string
	Status     string
	Body       string
	Header     string
	Footer     string
	Buttons    string
	Variables  int16
	UpdatedAt  int64
}

func (m *WhatsappTemplate) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ProviderID, &m.ID)
	t.Col(&m.Language).Default("''::text")
	t.Col(&m.Category).Default("''::text")
	t.Col(&m.Status).Default("''::text")
	t.Col(&m.Body).Default("''::text")
	t.Col(&m.Header).Default("''::text")
	t.Col(&m.Footer).Default("''::text")
	t.Col(&m.Buttons).Default("''::text")
	t.Col(&m.Variables).Default("0")
}

// WhatsappMessage is table whatsapp_messages.
type WhatsappMessage struct {
	ID             [16]byte
	TenantID       [16]byte
	ProviderID     [16]byte
	IdempotencyKey string
	RequestHash    string
	Name           string
	Mode           int16
	TemplateID     string
	TemplateName   string
	Language       string
	Recipients     int32
	BroadcastID    string
	ContactListID  string
	BulkState      int16
	BulkError      string
	BulkParams     string
	SendAt         int64
	NextCheckAt    int64
	ClaimToken     string
	ClaimedAt      int64
	Metadata       string
	CreatedAt      int64
	UpdatedAt      int64
}

func (m *WhatsappMessage) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Name).Default("''::text")
	t.Col(&m.TemplateName).Default("''::text")
	t.Col(&m.Recipients).Default("0")
	t.Col(&m.BroadcastID).Default("''::text")
	t.Col(&m.ContactListID).Default("''::text")
	t.Col(&m.BulkState).Default("0")
	t.Col(&m.BulkError).Default("''::text")
	t.Col(&m.BulkParams).Default("''::text")
	t.Col(&m.SendAt).Default("0")
	t.Col(&m.NextCheckAt).Default("0")
	t.Col(&m.ClaimToken).Default("''::text")
	t.Col(&m.ClaimedAt).Default("0")
	t.Col(&m.Metadata).Default("''::text")
	t.UniqueNamed("whatsapp_messages_tenant_id_idempotency_key_key", &m.TenantID, &m.IdempotencyKey)
	t.Index(&m.TenantID, &m.CreatedAt).Named("idx_whatsapp_messages_tenant_created")
	t.Index(&m.BulkState, &m.NextCheckAt).Named("idx_whatsapp_messages_bulk_due")
}

// WhatsappDelivery is table whatsapp_deliveries.
type WhatsappDelivery struct {
	ID            [16]byte
	TenantID      [16]byte
	MessageID     [16]byte
	ProviderID    [16]byte
	ToNumber      string
	ToName        string
	Params        string
	Outcome       int16
	Status        int16
	StatusAt      int64
	Attempts      int32
	NextAttemptAt int64
	ClaimToken    string
	ClaimedAt     int64
	BroadcastID   string
	WaMessageID   string
	HttpStatus    int16
	ErrorText     string
	CreatedAt     int64
	UpdatedAt     int64
}

func (m *WhatsappDelivery) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Name("whatsapp_deliveries")
	t.Col(&m.ToName).Default("''::text")
	t.Col(&m.Params).Default("''::text")
	t.Col(&m.Status).Default("0")
	t.Col(&m.StatusAt).Default("0")
	t.Col(&m.Attempts).Default("0")
	t.Col(&m.NextAttemptAt).Default("0")
	t.Col(&m.ClaimToken).Default("''::text")
	t.Col(&m.ClaimedAt).Default("0")
	t.Col(&m.BroadcastID).Default("''::text")
	t.Col(&m.WaMessageID).Default("''::text")
	t.Col(&m.HttpStatus).Default("0")
	t.Col(&m.ErrorText).Default("''::text")
	t.Index(&m.Outcome, &m.NextAttemptAt).Named("idx_whatsapp_deliveries_due")
	t.Index(&m.TenantID, &m.CreatedAt).Named("idx_whatsapp_deliveries_tenant_created")
	t.Index(&m.MessageID).Named("idx_whatsapp_deliveries_message")
	t.Index(&m.BroadcastID, &m.ToNumber).Named("idx_whatsapp_deliveries_broadcast")
	t.Index(&m.Outcome, &m.Status, &m.CreatedAt).Named("idx_whatsapp_deliveries_awaiting")
}

// WhatsappConversation is table whatsapp_conversations.
type WhatsappConversation struct {
	ID             [16]byte
	TenantID       [16]byte
	ProviderID     [16]byte
	RoomID         string
	CustomerNumber string
	CustomerName   string
	Cloud          bool
	LastInboundAt  int64
	LastMessageAt  int64
	LastPreview    string
	Unread         int32
	CreatedAt      int64
	UpdatedAt      int64
}

func (m *WhatsappConversation) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.CustomerName).Default("''::text")
	t.Col(&m.Cloud).Default("false")
	t.Col(&m.LastInboundAt).Default("0")
	t.Col(&m.LastPreview).Default("''::text")
	t.Col(&m.Unread).Default("0")
	t.UniqueNamed("whatsapp_conversations_provider_id_room_id_key", &m.ProviderID, &m.RoomID)
	t.Index(&m.TenantID, &m.LastMessageAt).Named("idx_whatsapp_conversations_tenant_last")
}

// WhatsappChatMessage is table whatsapp_chat_messages.
type WhatsappChatMessage struct {
	ID             [16]byte
	TenantID       [16]byte
	ConversationID [16]byte
	QontakID       string
	Direction      int16
	SenderName     string
	Type           string
	Text           string
	MediaURL       string
	Status         int16
	ErrorText      string
	CreatedAt      int64
	UpdatedAt      int64
}

func (m *WhatsappChatMessage) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.SenderName).Default("''::text")
	t.Col(&m.Text).Default("''::text")
	t.Col(&m.MediaURL).Default("''::text")
	t.Col(&m.Status).Default("0")
	t.Col(&m.ErrorText).Default("''::text")
	t.UniqueNamed("whatsapp_chat_messages_conversation_id_qontak_id_key", &m.ConversationID, &m.QontakID)
	t.Index(&m.QontakID).Named("idx_whatsapp_chat_messages_qontak")
	t.Index(&m.ConversationID, &m.CreatedAt).Named("idx_whatsapp_chat_messages_conversation_created")
}

// TelegramBot is table telegram_bots.
type TelegramBot struct {
	ID                      [16]byte
	TenantID                [16]byte
	Name                    string
	Credentials             string
	TelegramID              int64
	Username                string
	FirstName               string
	CanJoinGroups           bool
	CanReadAllGroupMessages bool
	RateLimitPerSecond      int32
	WebhookSecretHash       string
	WebhookBaseURL          string
	WebhookConnectedAt      int64
	Health                  int16
	HealthSince             int64
	HealthNote              string
	CreatedAt               int64
	UpdatedAt               int64
}

func (m *TelegramBot) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.TelegramID).Default("0")
	t.Col(&m.Username).Default("''::text")
	t.Col(&m.FirstName).Default("''::text")
	t.Col(&m.CanJoinGroups).Default("false")
	t.Col(&m.CanReadAllGroupMessages).Default("false")
	t.Col(&m.RateLimitPerSecond).Default("0")
	t.Col(&m.WebhookSecretHash).Default("''::text")
	t.Col(&m.WebhookBaseURL).Default("''::text")
	t.Col(&m.WebhookConnectedAt).Default("0")
	t.Col(&m.Health).Default("1")
	t.Col(&m.HealthSince).Default("0")
	t.Col(&m.HealthNote).Default("''::text")
	t.UniqueNamed("telegram_bots_tenant_id_name_key", &m.TenantID, &m.Name)
}

// TelegramMedia is table telegram_media.
type TelegramMedia struct {
	ID          [16]byte
	TenantID    [16]byte
	BotID       [16]byte
	FileName    string
	ContentType string
	Size        int64
	Content     []byte
	FileID      string
	CreatedAt   int64
}

func (m *TelegramMedia) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Name("telegram_media")
	t.Col(&m.ContentType).Default("''::text")
	t.Col(&m.FileID).Default("''::text")
	t.Index(&m.CreatedAt).Named("idx_telegram_media_created")
}

// TelegramMessage is table telegram_messages.
type TelegramMessage struct {
	ID             [16]byte
	TenantID       [16]byte
	BotID          [16]byte
	IdempotencyKey string
	RequestHash    string
	Name           string
	Content        string
	MediaID        string
	FileName       string
	FileID         string
	Recipients     int32
	Metadata       string
	CreatedAt      int64
	UpdatedAt      int64
}

func (m *TelegramMessage) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.Name).Default("''::text")
	t.Col(&m.MediaID).Default("''::text")
	t.Col(&m.FileName).Default("''::text")
	t.Col(&m.FileID).Default("''::text")
	t.Col(&m.Recipients).Default("0")
	t.Col(&m.Metadata).Default("''::text")
	t.UniqueNamed("telegram_messages_tenant_id_idempotency_key_key", &m.TenantID, &m.IdempotencyKey)
	t.Index(&m.TenantID, &m.CreatedAt).Named("idx_telegram_messages_tenant_created")
}

// TelegramDelivery is table telegram_deliveries.
type TelegramDelivery struct {
	ID                [16]byte
	TenantID          [16]byte
	MessageID         [16]byte
	BotID             [16]byte
	ChatID            string
	ChatName          string
	Outcome           int16
	Failure           int16
	Attempts          int32
	NextAttemptAt     int64
	ClaimToken        string
	ClaimedAt         int64
	SendingAt         int64
	TelegramMessageID int64
	HttpStatus        int16
	ErrorText         string
	SentAt            int64
	CreatedAt         int64
	UpdatedAt         int64
}

func (m *TelegramDelivery) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Name("telegram_deliveries")
	t.Col(&m.ChatName).Default("''::text")
	t.Col(&m.Failure).Default("0")
	t.Col(&m.Attempts).Default("0")
	t.Col(&m.NextAttemptAt).Default("0")
	t.Col(&m.ClaimToken).Default("''::text")
	t.Col(&m.ClaimedAt).Default("0")
	t.Col(&m.SendingAt).Default("0")
	t.Col(&m.TelegramMessageID).Default("0")
	t.Col(&m.HttpStatus).Default("0")
	t.Col(&m.ErrorText).Default("''::text")
	t.Col(&m.SentAt).Default("0")
	t.Index(&m.Outcome, &m.NextAttemptAt).Named("idx_telegram_deliveries_due")
	t.Index(&m.TenantID, &m.CreatedAt).Named("idx_telegram_deliveries_tenant_created")
	t.Index(&m.MessageID).Named("idx_telegram_deliveries_message")
}

// TelegramConversation is table telegram_conversations.
type TelegramConversation struct {
	ID            [16]byte
	TenantID      [16]byte
	BotID         [16]byte
	ChatID        string
	ChatType      string
	Title         string
	Username      string
	MemberStatus  string
	LastInboundAt int64
	LastMessageAt int64
	LastPreview   string
	Unread        int32
	CreatedAt     int64
	UpdatedAt     int64
}

func (m *TelegramConversation) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.ChatType).Default("''::text")
	t.Col(&m.Title).Default("''::text")
	t.Col(&m.Username).Default("''::text")
	t.Col(&m.MemberStatus).Default("''::text")
	t.Col(&m.LastInboundAt).Default("0")
	t.Col(&m.LastPreview).Default("''::text")
	t.Col(&m.Unread).Default("0")
	t.UniqueNamed("telegram_conversations_bot_id_chat_id_key", &m.BotID, &m.ChatID)
	t.Index(&m.TenantID, &m.LastMessageAt).Named("idx_telegram_conversations_tenant_last")
}

// TelegramChatMessage is table telegram_chat_messages.
type TelegramChatMessage struct {
	ID                [16]byte
	TenantID          [16]byte
	ConversationID    [16]byte
	BotID             [16]byte
	ExternalID        string
	TelegramMessageID int64
	Direction         int16
	SenderName        string
	SenderUsername    string
	Type              string
	Text              string
	FileID            string
	FileName          string
	MimeType          string
	FileSize          int64
	ReplyToMessageID  int64
	Edited            bool
	DeliveryID        string
	Outcome           int16
	ErrorText         string
	CreatedAt         int64
	UpdatedAt         int64
}

func (m *TelegramChatMessage) Schema(t *storm.Table) {
	t.PrimaryKey(&m.ID)
	t.Col(&m.TelegramMessageID).Default("0")
	t.Col(&m.SenderName).Default("''::text")
	t.Col(&m.SenderUsername).Default("''::text")
	t.Col(&m.Text).Default("''::text")
	t.Col(&m.FileID).Default("''::text")
	t.Col(&m.FileName).Default("''::text")
	t.Col(&m.MimeType).Default("''::text")
	t.Col(&m.FileSize).Default("0")
	t.Col(&m.ReplyToMessageID).Default("0")
	t.Col(&m.Edited).Default("false")
	t.Col(&m.DeliveryID).Default("''::text")
	t.Col(&m.Outcome).Default("0")
	t.Col(&m.ErrorText).Default("''::text")
	t.UniqueNamed("telegram_chat_messages_conversation_id_external_id_key", &m.ConversationID, &m.ExternalID)
	t.Index(&m.ConversationID, &m.CreatedAt).Named("idx_telegram_chat_messages_conversation_created")
	t.Index(&m.TenantID, &m.CreatedAt).Named("idx_telegram_chat_messages_tenant_created")
	t.Index(&m.DeliveryID).Named("idx_telegram_chat_messages_delivery")
}

// ProviderResponse is table provider_responses.
type ProviderResponse struct {
	TenantID   [16]byte
	MessageID  string
	Subject    string
	Kind       int16
	Channel    int16
	Source     string
	Via        string
	HttpStatus int32
	Body       string
	ExternalID string
	At         int64
}

func (m *ProviderResponse) Schema(t *storm.Table) {
	t.PrimaryKey(&m.TenantID, &m.MessageID, &m.Subject, &m.Kind)
	t.Col(&m.Via).Default("''::text")
	t.Col(&m.HttpStatus).Default("0")
	t.Col(&m.ExternalID).Default("''::text")
	t.Index(&m.TenantID, &m.ExternalID).Named("idx_provider_responses_external")
	t.Index(&m.Channel, &m.At).Named("idx_provider_responses_channel_at")
}
