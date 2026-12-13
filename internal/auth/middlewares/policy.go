package middlewares

import (
	"github.com/gsoultan/panmail/api/panmail/v1/panmailv1connect"
	"github.com/gsoultan/panmail/internal/auth/entities"
)

// Role names as they appear in tokens and the users table. The definitions
// live in entities so that usecases can share them without importing a
// middleware; these aliases keep the policy readable.
const (
	RoleViewer     = entities.RoleViewer
	RoleEditor     = entities.RoleEditor
	RoleAdmin      = entities.RoleAdmin
	RoleSuperAdmin = entities.RoleSuperAdmin
)

var roleLevel = map[string]int{
	RoleViewer:     1,
	RoleEditor:     2,
	RoleAdmin:      3,
	RoleSuperAdmin: 4,
}

// access describes who may call one procedure.
//
// The zero value denies everyone, which is what an unlisted procedure gets.
type access struct {
	// public allows unauthenticated callers.
	public bool
	// minRole is the lowest user role accepted. Empty means no user role is
	// sufficient (i.e. the procedure is public, or API-key only).
	minRole string
	// scope is the capability an API key must hold. Empty means API keys may
	// not call this procedure at all.
	scope entities.Scope
}

// procedurePolicy is the complete authorization table. It is exhaustive by
// design: anything absent is denied, so a newly added RPC is unreachable until
// somebody states who may call it. Keys are the generated procedure constants,
// so a renamed method breaks the build rather than silently losing its rule.
var procedurePolicy = map[string]access{
	// --- Public: the sign-in handshake and first-run status ------------------
	panmailv1connect.AuthServiceSignInProcedure:          {public: true},
	panmailv1connect.AuthServiceSignOutProcedure:         {public: true},
	panmailv1connect.AuthServiceVerifyTwoFactorProcedure: {public: true},
	panmailv1connect.SetupServiceGetSetupStatusProcedure: {public: true},

	// Setup runs before any user exists, so it cannot require a role. Both of
	// these are instead guarded by the usecase, which refuses once the instance
	// is configured — otherwise TestDatabaseConnection would remain a permanent
	// unauthenticated way to dial arbitrary hosts.
	panmailv1connect.SetupServiceSetupProcedure:                  {public: true},
	panmailv1connect.SetupServiceTestDatabaseConnectionProcedure: {public: true},

	// --- Any signed-in user -------------------------------------------------
	panmailv1connect.AuthServiceGetCurrentUserProcedure: {minRole: RoleViewer},

	// Reading which tenants you may act in is how the console builds its own
	// switcher, so it is open to any signed-in user. Naming somebody else
	// requires administrator, which the handler enforces — the policy table
	// cannot express "depends on the argument".
	panmailv1connect.UserServiceListUserTenantsProcedure:  {minRole: RoleViewer},
	panmailv1connect.AuthServiceSetupTwoFactorProcedure:   {minRole: RoleViewer},
	panmailv1connect.AuthServiceEnableTwoFactorProcedure:  {minRole: RoleViewer},
	panmailv1connect.AuthServiceDisableTwoFactorProcedure: {minRole: RoleViewer},

	// --- Super admin only ---------------------------------------------------
	panmailv1connect.TenantServiceCreateTenantProcedure: {minRole: RoleSuperAdmin},
	panmailv1connect.TenantServiceUpdateTenantProcedure: {minRole: RoleSuperAdmin},
	panmailv1connect.TenantServiceDeleteTenantProcedure: {minRole: RoleSuperAdmin},
	panmailv1connect.TenantServiceListTenantsProcedure:  {minRole: RoleSuperAdmin},

	// Membership crosses a tenant boundary by definition: it names a tenant
	// other than the one the caller is acting in, and grants standing there.
	// An administrator is confined to their own tenant, so neither of these is
	// theirs to make — only a super admin sees every tenant and can be held
	// responsible for lending an account to one.
	panmailv1connect.UserServiceAssignUserToTenantProcedure:   {minRole: RoleSuperAdmin},
	panmailv1connect.UserServiceRemoveUserFromTenantProcedure: {minRole: RoleSuperAdmin},

	// System settings are one row for the whole deployment: the base URL in
	// every tracking link, the retention that deletes every tenant's mail,
	// the redaction applied to every stored body. Administrator is a tenant
	// role, and letting one tenant's administrator set those for everybody
	// else is the confinement above turned inside out.
	panmailv1connect.SystemSettingsServiceUpdateSettingsProcedure: {minRole: RoleSuperAdmin},

	// The SMTP listener is one port for the whole deployment, so it is the
	// deployment's operator's to open, for the same reason. The absent scope
	// is doing real work too: it denies API keys outright. The SMTP password
	// is an API key, so a key that could enable the listener would be a
	// credential able to widen the surface on which its own kind is accepted.
	panmailv1connect.SystemSettingsServiceUpdateSmtpSubmissionProcedure: {minRole: RoleSuperAdmin},

	// One key seals every tenant's provider passwords, so it is the
	// deployment's operator's. Reading it is restricted too: the response
	// carries no key material, but which key is in use and whether a change
	// was interrupted is the operator's business only. No scope, so no API
	// key can replace the key that protects the credentials behind it.
	panmailv1connect.SystemSettingsServiceGetDataKeyProcedure:    {minRole: RoleSuperAdmin},
	panmailv1connect.SystemSettingsServiceChangeDataKeyProcedure: {minRole: RoleSuperAdmin},

	// Whether a newer release exists, and installing it. Installing restarts
	// the gateway for every tenant, so it is the deployment's call, as the
	// settings that choose automatic updates are. Checking is gated the same
	// way: each forced check spends a request of the address's GitHub quota.
	panmailv1connect.SystemServiceCheckForUpdateProcedure: {minRole: RoleSuperAdmin},
	panmailv1connect.SystemServiceApplyUpdateProcedure:    {minRole: RoleSuperAdmin},

	// Performance metrics are the host's: CPU, memory, load, disk, open files
	// and the send rate summed over every tenant. None of it is scoped to the
	// caller's tenant, so a tenant administrator reading it would be watching
	// every other tenant's traffic and the machine they share.
	panmailv1connect.EventServiceGetPerformanceMetricsProcedure: {minRole: RoleSuperAdmin},

	// --- Administrator ------------------------------------------------------
	panmailv1connect.ApiKeyServiceCreateApiKeyProcedure:  {minRole: RoleAdmin},
	panmailv1connect.ApiKeyServiceListApiKeysProcedure:   {minRole: RoleAdmin},
	panmailv1connect.ApiKeyServiceUpdateApiKeyProcedure:  {minRole: RoleAdmin},
	panmailv1connect.ApiKeyServiceDeleteApiKeyProcedure:  {minRole: RoleAdmin},
	panmailv1connect.ApiKeyServiceEnableApiKeyProcedure:  {minRole: RoleAdmin},
	panmailv1connect.ApiKeyServiceDisableApiKeyProcedure: {minRole: RoleAdmin},
	panmailv1connect.UserServiceCreateUserProcedure:      {minRole: RoleAdmin},
	// Sent copies hold mailbox passwords, so the setting is an administrator's
	// and no API key scope reaches it.
	panmailv1connect.SentCopyServiceGetSentCopySettingsProcedure:    {minRole: RoleAdmin},
	panmailv1connect.SentCopyServiceUpdateSentCopySettingsProcedure: {minRole: RoleAdmin},
	panmailv1connect.SentCopyServiceListSentCopyMailboxesProcedure:  {minRole: RoleAdmin},
	panmailv1connect.SentCopyServiceSaveSentCopyMailboxProcedure:    {minRole: RoleAdmin},
	panmailv1connect.SentCopyServiceDeleteSentCopyMailboxProcedure:  {minRole: RoleAdmin},
	panmailv1connect.UserServiceListUsersProcedure:                  {minRole: RoleAdmin},
	panmailv1connect.UserServiceDeleteUserProcedure:                 {minRole: RoleAdmin},
	panmailv1connect.UserServiceUpdateUserRoleProcedure:             {minRole: RoleAdmin},
	panmailv1connect.UserServiceUpdateUserTwoFactorProcedure:        {minRole: RoleAdmin},

	// --- Editor: configuration changes --------------------------------------
	panmailv1connect.EmailProviderServiceCreateEmailProviderProcedure:     {minRole: RoleEditor, scope: entities.ScopeProvidersWrite},
	panmailv1connect.EmailProviderServiceUpdateEmailProviderProcedure:     {minRole: RoleEditor, scope: entities.ScopeProvidersWrite},
	panmailv1connect.EmailProviderServiceDeleteEmailProviderProcedure:     {minRole: RoleEditor, scope: entities.ScopeProvidersWrite},
	panmailv1connect.EmailProviderServiceTestEmailProviderProcedure:       {minRole: RoleEditor, scope: entities.ScopeProvidersWrite},
	panmailv1connect.EmailProviderServiceTestEmailProviderConfigProcedure: {minRole: RoleEditor, scope: entities.ScopeProvidersWrite},
	panmailv1connect.TemplateServiceCreateTemplateProcedure:               {minRole: RoleEditor, scope: entities.ScopeTemplatesWrite},
	panmailv1connect.TemplateServiceUpdateTemplateProcedure:               {minRole: RoleEditor, scope: entities.ScopeTemplatesWrite},
	panmailv1connect.TemplateServiceDeleteTemplateProcedure:               {minRole: RoleEditor, scope: entities.ScopeTemplatesWrite},
	panmailv1connect.EmailFilterServiceCreateFilterRuleProcedure:          {minRole: RoleEditor, scope: entities.ScopeFiltersWrite},
	panmailv1connect.EmailFilterServiceUpdateFilterRuleProcedure:          {minRole: RoleEditor, scope: entities.ScopeFiltersWrite},
	panmailv1connect.EmailFilterServiceDeleteFilterRuleProcedure:          {minRole: RoleEditor, scope: entities.ScopeFiltersWrite},

	// Releasing and rejecting are held to a higher bar than editing a rule.
	// Editing changes what happens to the next message; releasing puts a
	// message on the wire now, and an integration that manages rules should not
	// be able to empty the quarantine.
	panmailv1connect.EmailFilterServiceReleaseFilteredMessageProcedure: {minRole: RoleAdmin, scope: entities.ScopeFiltersRelease},
	panmailv1connect.EmailFilterServiceRejectFilteredMessageProcedure:  {minRole: RoleAdmin, scope: entities.ScopeFiltersRelease},

	panmailv1connect.SuppressionServiceAddSuppressionProcedure:     {minRole: RoleEditor, scope: entities.ScopeSuppressionsWrite},
	panmailv1connect.SuppressionServiceImportSuppressionsProcedure: {minRole: RoleEditor, scope: entities.ScopeSuppressionsWrite},
	panmailv1connect.SuppressionServiceRemoveSuppressionProcedure:  {minRole: RoleEditor, scope: entities.ScopeSuppressionsWrite},
	panmailv1connect.WebhookServiceCreateWebhookProcedure:          {minRole: RoleEditor, scope: entities.ScopeWebhooksWrite},
	panmailv1connect.WebhookServiceUpdateWebhookProcedure:          {minRole: RoleEditor, scope: entities.ScopeWebhooksWrite},
	panmailv1connect.WebhookServiceDeleteWebhookProcedure:          {minRole: RoleEditor, scope: entities.ScopeWebhooksWrite},
	// A test makes the gateway POST to the subscription's URL, so it is held
	// to the same bar as changing where that URL points.
	panmailv1connect.WebhookServiceTestWebhookProcedure: {minRole: RoleEditor, scope: entities.ScopeWebhooksWrite},

	// --- Push ---------------------------------------------------------------
	// Its own scopes: a key for a mobile backend sends pushes, not mail.
	panmailv1connect.PushServiceCreatePushProviderProcedure:    {minRole: RoleEditor, scope: entities.ScopePushWrite},
	panmailv1connect.PushServiceUpdatePushProviderProcedure:    {minRole: RoleEditor, scope: entities.ScopePushWrite},
	panmailv1connect.PushServiceDeletePushProviderProcedure:    {minRole: RoleEditor, scope: entities.ScopePushWrite},
	panmailv1connect.PushServiceVerifyPushProviderProcedure:    {minRole: RoleEditor, scope: entities.ScopePushWrite},
	panmailv1connect.PushServiceClearInvalidPushTokenProcedure: {minRole: RoleEditor, scope: entities.ScopePushWrite},
	panmailv1connect.PushServiceRetryPushDeliveriesProcedure:   {minRole: RoleEditor, scope: entities.ScopePushWrite},
	panmailv1connect.PushServiceSendPushProcedure:              {minRole: RoleEditor, scope: entities.ScopePushSend},
	// Validate calls FCM and records the dead tokens it finds, so it is a
	// send-side action, not a read.
	panmailv1connect.PushServiceValidatePushProcedure:          {minRole: RoleEditor, scope: entities.ScopePushSend},
	panmailv1connect.PushServiceListPushProvidersProcedure:     {minRole: RoleViewer, scope: entities.ScopePushRead},
	panmailv1connect.PushServiceGetPushProviderProcedure:       {minRole: RoleViewer, scope: entities.ScopePushRead},
	panmailv1connect.PushServiceGetPushMessageProcedure:        {minRole: RoleViewer, scope: entities.ScopePushRead},
	panmailv1connect.PushServiceListPushDeliveriesProcedure:    {minRole: RoleViewer, scope: entities.ScopePushRead},
	panmailv1connect.PushServiceGetPushReportProcedure:         {minRole: RoleViewer, scope: entities.ScopePushRead},
	panmailv1connect.PushServiceListInvalidPushTokensProcedure: {minRole: RoleViewer, scope: entities.ScopePushRead},

	// --- WhatsApp -----------------------------------------------------------
	// Discovering numbers calls Qontak with the credentials given, so it is
	// held to the bar of adding them.
	panmailv1connect.WhatsAppServiceDiscoverWhatsAppNumbersProcedure:      {minRole: RoleEditor, scope: entities.ScopeWhatsAppWrite},
	panmailv1connect.WhatsAppServiceCreateWhatsAppProviderProcedure:       {minRole: RoleEditor, scope: entities.ScopeWhatsAppWrite},
	panmailv1connect.WhatsAppServiceUpdateWhatsAppProviderProcedure:       {minRole: RoleEditor, scope: entities.ScopeWhatsAppWrite},
	panmailv1connect.WhatsAppServiceDeleteWhatsAppProviderProcedure:       {minRole: RoleEditor, scope: entities.ScopeWhatsAppWrite},
	panmailv1connect.WhatsAppServiceVerifyWhatsAppProviderProcedure:       {minRole: RoleEditor, scope: entities.ScopeWhatsAppWrite},
	panmailv1connect.WhatsAppServiceConnectWhatsAppWebhooksProcedure:      {minRole: RoleEditor, scope: entities.ScopeWhatsAppWrite},
	panmailv1connect.WhatsAppServiceSyncWhatsAppTemplatesProcedure:        {minRole: RoleEditor, scope: entities.ScopeWhatsAppWrite},
	panmailv1connect.WhatsAppServiceCreateWhatsAppTemplateProcedure:       {minRole: RoleEditor, scope: entities.ScopeWhatsAppWrite},
	panmailv1connect.WhatsAppServiceRetryWhatsAppDeliveriesProcedure:      {minRole: RoleEditor, scope: entities.ScopeWhatsAppWrite},
	panmailv1connect.WhatsAppServiceSendWhatsAppProcedure:                 {minRole: RoleEditor, scope: entities.ScopeWhatsAppSend},
	panmailv1connect.WhatsAppServiceReplyWhatsAppProcedure:                {minRole: RoleEditor, scope: entities.ScopeWhatsAppSend},
	panmailv1connect.WhatsAppServiceUploadWhatsAppMediaProcedure:          {minRole: RoleEditor, scope: entities.ScopeWhatsAppSend},
	panmailv1connect.WhatsAppServiceMarkWhatsAppConversationReadProcedure: {minRole: RoleEditor, scope: entities.ScopeWhatsAppSend},
	panmailv1connect.WhatsAppServiceListWhatsAppProvidersProcedure:        {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceGetWhatsAppProviderProcedure:          {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceListWhatsAppTemplatesProcedure:        {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceGetWhatsAppMessageProcedure:           {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceListWhatsAppMessagesProcedure:         {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceListWhatsAppDeliveriesProcedure:       {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceGetWhatsAppReportProcedure:            {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceListWhatsAppConversationsProcedure:    {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceListWhatsAppChatMessagesProcedure:     {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceGetWhatsAppHistoryProcedure:           {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},
	panmailv1connect.WhatsAppServiceSearchWhatsAppMessagesProcedure:       {minRole: RoleViewer, scope: entities.ScopeWhatsAppRead},

	// --- Telegram -----------------------------------------------------------
	panmailv1connect.TelegramServiceCreateTelegramBotProcedure:            {minRole: RoleEditor, scope: entities.ScopeTelegramWrite},
	panmailv1connect.TelegramServiceUpdateTelegramBotProcedure:            {minRole: RoleEditor, scope: entities.ScopeTelegramWrite},
	panmailv1connect.TelegramServiceDeleteTelegramBotProcedure:            {minRole: RoleEditor, scope: entities.ScopeTelegramWrite},
	panmailv1connect.TelegramServiceVerifyTelegramBotProcedure:            {minRole: RoleEditor, scope: entities.ScopeTelegramWrite},
	panmailv1connect.TelegramServiceConnectTelegramWebhookProcedure:       {minRole: RoleEditor, scope: entities.ScopeTelegramWrite},
	panmailv1connect.TelegramServiceDisconnectTelegramWebhookProcedure:    {minRole: RoleEditor, scope: entities.ScopeTelegramWrite},
	panmailv1connect.TelegramServiceRetryTelegramDeliveriesProcedure:      {minRole: RoleEditor, scope: entities.ScopeTelegramWrite},
	panmailv1connect.TelegramServiceSendTelegramProcedure:                 {minRole: RoleEditor, scope: entities.ScopeTelegramSend},
	panmailv1connect.TelegramServiceReplyTelegramProcedure:                {minRole: RoleEditor, scope: entities.ScopeTelegramSend},
	panmailv1connect.TelegramServiceUploadTelegramMediaProcedure:          {minRole: RoleEditor, scope: entities.ScopeTelegramSend},
	panmailv1connect.TelegramServiceMarkTelegramConversationReadProcedure: {minRole: RoleEditor, scope: entities.ScopeTelegramSend},
	panmailv1connect.TelegramServiceListTelegramBotsProcedure:             {minRole: RoleViewer, scope: entities.ScopeTelegramRead},
	panmailv1connect.TelegramServiceGetTelegramBotProcedure:               {minRole: RoleViewer, scope: entities.ScopeTelegramRead},
	panmailv1connect.TelegramServiceGetTelegramMessageProcedure:           {minRole: RoleViewer, scope: entities.ScopeTelegramRead},
	panmailv1connect.TelegramServiceListTelegramMessagesProcedure:         {minRole: RoleViewer, scope: entities.ScopeTelegramRead},
	panmailv1connect.TelegramServiceListTelegramDeliveriesProcedure:       {minRole: RoleViewer, scope: entities.ScopeTelegramRead},
	panmailv1connect.TelegramServiceGetTelegramReportProcedure:            {minRole: RoleViewer, scope: entities.ScopeTelegramRead},
	panmailv1connect.TelegramServiceListTelegramConversationsProcedure:    {minRole: RoleViewer, scope: entities.ScopeTelegramRead},
	panmailv1connect.TelegramServiceListTelegramChatMessagesProcedure:     {minRole: RoleViewer, scope: entities.ScopeTelegramRead},
	panmailv1connect.TelegramServiceSearchTelegramMessagesProcedure:       {minRole: RoleViewer, scope: entities.ScopeTelegramRead},
	panmailv1connect.TelegramServiceDownloadTelegramFileProcedure:         {minRole: RoleViewer, scope: entities.ScopeTelegramRead},

	// Sending is the one action an API key is expected to perform.
	panmailv1connect.EmailServiceSendEmailProcedure: {minRole: RoleEditor, scope: entities.ScopeEmailSend},

	// --- Viewer: read-only --------------------------------------------------
	panmailv1connect.EmailProviderServiceGetEmailProviderProcedure:   {minRole: RoleViewer, scope: entities.ScopeProvidersRead},
	panmailv1connect.EmailProviderServiceListEmailProvidersProcedure: {minRole: RoleViewer, scope: entities.ScopeProvidersRead},
	// Reads public DNS and reports on it. It touches the stored DKIM private
	// key to derive the matching public half, but returns neither the key nor
	// anything derived from it beyond a yes/no, so it stays a read.
	panmailv1connect.EmailProviderServiceCheckDomainHealthProcedure:  {minRole: RoleViewer, scope: entities.ScopeProvidersRead},
	panmailv1connect.TemplateServiceGetTemplateProcedure:             {minRole: RoleViewer, scope: entities.ScopeTemplatesRead},
	panmailv1connect.TemplateServiceListTemplatesProcedure:           {minRole: RoleViewer, scope: entities.ScopeTemplatesRead},
	panmailv1connect.EmailFilterServiceListFilterRulesProcedure:      {minRole: RoleViewer, scope: entities.ScopeFiltersRead},
	panmailv1connect.EmailFilterServiceListFilteredMessagesProcedure: {minRole: RoleViewer, scope: entities.ScopeFiltersRead},
	panmailv1connect.EmailFilterServiceGetFilteredMessageProcedure:   {minRole: RoleViewer, scope: entities.ScopeFiltersRead},

	panmailv1connect.SuppressionServiceListSuppressionsProcedure:    {minRole: RoleViewer, scope: entities.ScopeSuppressionsRead},
	panmailv1connect.SuppressionServiceCheckSuppressionProcedure:    {minRole: RoleViewer, scope: entities.ScopeSuppressionsRead},
	panmailv1connect.WebhookServiceListWebhooksProcedure:            {minRole: RoleViewer, scope: entities.ScopeWebhooksRead},
	panmailv1connect.WebhookServiceListWebhookEventSamplesProcedure: {minRole: RoleViewer, scope: entities.ScopeWebhooksRead},
	panmailv1connect.EventServiceListEventsProcedure:                {minRole: RoleViewer, scope: entities.ScopeEventsRead},
	panmailv1connect.EventServiceGetEventProcedure:                  {minRole: RoleViewer, scope: entities.ScopeEventsRead},
	panmailv1connect.EventServiceGetMetricsProcedure:                {minRole: RoleViewer, scope: entities.ScopeEventsRead},
	panmailv1connect.EventServiceGetTimeSeriesMetricsProcedure:      {minRole: RoleViewer, scope: entities.ScopeEventsRead},
	// The stream tells a reader of the counts above when to read them again.
	// Its host figures are a super administrator's alone, as
	// GetPerformanceMetrics is; the handler refuses anyone else who asks for
	// them, since this table cannot express "depends on the argument".
	panmailv1connect.EventServiceStreamDashboardProcedure:      {minRole: RoleViewer, scope: entities.ScopeEventsRead},
	panmailv1connect.InboundServiceListInboundEmailsProcedure:  {minRole: RoleViewer, scope: entities.ScopeInboundRead},
	panmailv1connect.InboundServiceGetInboundEmailProcedure:    {minRole: RoleViewer, scope: entities.ScopeInboundRead},
	panmailv1connect.SystemSettingsServiceGetSettingsProcedure: {minRole: RoleViewer},
	// The About page: version, description and copyright. Nothing secret.
	panmailv1connect.SystemServiceGetAboutProcedure: {minRole: RoleViewer},

	// Archives describe the deployment rather than one tenant's mail, so they
	// stay with signed-in operators only.
	panmailv1connect.EventServiceListArchivesProcedure:    {minRole: RoleViewer},
	panmailv1connect.EventServiceDownloadArchiveProcedure: {minRole: RoleViewer},
	panmailv1connect.LogServiceListLogsProcedure:          {minRole: RoleAdmin},
	panmailv1connect.LogServiceStreamLogsProcedure:        {minRole: RoleAdmin},
}

// lookupPolicy returns the rule for a procedure and whether one exists.
func lookupPolicy(procedure string) (access, bool) {
	rule, ok := procedurePolicy[procedure]
	return rule, ok
}

// roleSatisfies reports whether the caller's role meets the required minimum.
func roleSatisfies(role, minRole string) bool {
	if minRole == "" {
		return false
	}
	have, ok := roleLevel[role]
	if !ok {
		return false
	}
	return have >= roleLevel[minRole]
}
