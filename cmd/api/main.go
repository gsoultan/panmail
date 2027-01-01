package main

//go:generate bun run --cwd ../../web build

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"connectrpc.com/connect"
	"connectrpc.com/grpchealth"
	"github.com/gsoultan/panmail/api/panmail/v1/panmailv1connect"
	authmiddlewares "github.com/gsoultan/panmail/internal/auth/middlewares"
	authstores "github.com/gsoultan/panmail/internal/auth/repositories/stores/postgres"
	authservices "github.com/gsoultan/panmail/internal/auth/services"
	authusecases "github.com/gsoultan/panmail/internal/auth/usecases"
	"github.com/gsoultan/panmail/internal/backup"
	"github.com/gsoultan/panmail/internal/config"
	emailstores "github.com/gsoultan/panmail/internal/email/repositories/stores/postgres"
	emailservices "github.com/gsoultan/panmail/internal/email/services"
	emailconnect "github.com/gsoultan/panmail/internal/email/transports/connect"
	emailsmtp "github.com/gsoultan/panmail/internal/email/transports/smtp"
	emailusecases "github.com/gsoultan/panmail/internal/email/usecases"
	"github.com/gsoultan/panmail/internal/email_provider/repositories/stores/postgres"
	providerservices "github.com/gsoultan/panmail/internal/email_provider/services"
	providerconnect "github.com/gsoultan/panmail/internal/email_provider/transports/connect"
	providerusecases "github.com/gsoultan/panmail/internal/email_provider/usecases"
	"github.com/gsoultan/panmail/internal/emailfilter"
	emailfilterservices "github.com/gsoultan/panmail/internal/emailfilter/services"
	emailfilterpostgres "github.com/gsoultan/panmail/internal/emailfilter/stores/postgres"
	eventrepos "github.com/gsoultan/panmail/internal/event/repositories/stores"
	eventstores "github.com/gsoultan/panmail/internal/event/repositories/stores/pebble"
	eventpostgres "github.com/gsoultan/panmail/internal/event/repositories/stores/postgres"
	eventservices "github.com/gsoultan/panmail/internal/event/services"
	eventhttp "github.com/gsoultan/panmail/internal/event/transports/http"
	eventusecases "github.com/gsoultan/panmail/internal/event/usecases"
	"github.com/gsoultan/panmail/internal/health"
	inboundstores "github.com/gsoultan/panmail/internal/inbound/repositories/stores/pebble"
	inboundpostgres "github.com/gsoultan/panmail/internal/inbound/repositories/stores/postgres"
	inboundservices "github.com/gsoultan/panmail/internal/inbound/services"
	inboundhttp "github.com/gsoultan/panmail/internal/inbound/transports/http"
	inboundusecases "github.com/gsoultan/panmail/internal/inbound/usecases"
	inboundworker "github.com/gsoultan/panmail/internal/inbound/worker"
	"github.com/gsoultan/panmail/internal/logging"
	migrator "github.com/gsoultan/panmail/internal/migrate"
	"github.com/gsoultan/panmail/internal/observability"
	pushstores "github.com/gsoultan/panmail/internal/push/repositories/stores/postgres"
	pushservices "github.com/gsoultan/panmail/internal/push/services"
	pushusecases "github.com/gsoultan/panmail/internal/push/usecases"
	"github.com/gsoultan/panmail/internal/ratelimit"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/retention"
	sentcopystores "github.com/gsoultan/panmail/internal/sent_copy/repositories/stores/postgres"
	sentcopyservices "github.com/gsoultan/panmail/internal/sent_copy/services"
	sentcopyusecases "github.com/gsoultan/panmail/internal/sent_copy/usecases"
	setupservices "github.com/gsoultan/panmail/internal/setup/services"
	setupusecases "github.com/gsoultan/panmail/internal/setup/usecases"
	smtpsubmissionstores "github.com/gsoultan/panmail/internal/smtp_submission/repositories/stores/postgres"
	smtpusecases "github.com/gsoultan/panmail/internal/smtp_submission/usecases"
	suppressionstores "github.com/gsoultan/panmail/internal/suppression/repositories/stores/postgres"
	suppressionservices "github.com/gsoultan/panmail/internal/suppression/services"
	suppressionusecases "github.com/gsoultan/panmail/internal/suppression/usecases"
	systemsettings "github.com/gsoultan/panmail/internal/system_settings"
	settingsentities "github.com/gsoultan/panmail/internal/system_settings/entities"
	settingsrepos "github.com/gsoultan/panmail/internal/system_settings/repositories"
	settingsstores "github.com/gsoultan/panmail/internal/system_settings/repositories/stores/postgres"
	settingsservices "github.com/gsoultan/panmail/internal/system_settings/services"
	settingsusecases "github.com/gsoultan/panmail/internal/system_settings/usecases"
	telegramstores "github.com/gsoultan/panmail/internal/telegram/repositories/stores/postgres"
	telegramservices "github.com/gsoultan/panmail/internal/telegram/services"
	telegramhttp "github.com/gsoultan/panmail/internal/telegram/transports/http"
	telegramusecases "github.com/gsoultan/panmail/internal/telegram/usecases"
	templatestores "github.com/gsoultan/panmail/internal/template/repositories/stores/postgres"
	templateservices "github.com/gsoultan/panmail/internal/template/services"
	templateusecases "github.com/gsoultan/panmail/internal/template/usecases"
	tenantstores "github.com/gsoultan/panmail/internal/tenant/repositories/stores/postgres"
	tenantservices "github.com/gsoultan/panmail/internal/tenant/services"
	tenantusecases "github.com/gsoultan/panmail/internal/tenant/usecases"
	"github.com/gsoultan/panmail/internal/update"
	updateservices "github.com/gsoultan/panmail/internal/update/services"
	webhookstores "github.com/gsoultan/panmail/internal/webhook/repositories/stores/postgres"
	webhookservices "github.com/gsoultan/panmail/internal/webhook/services"
	webhookusecases "github.com/gsoultan/panmail/internal/webhook/usecases"
	webhookworker "github.com/gsoultan/panmail/internal/webhook/worker"
	"github.com/gsoultan/panmail/internal/webui"
	whatsappstores "github.com/gsoultan/panmail/internal/whatsapp/repositories/stores/postgres"
	whatsappservices "github.com/gsoultan/panmail/internal/whatsapp/services"
	whatsapphttp "github.com/gsoultan/panmail/internal/whatsapp/transports/http"
	whatsappusecases "github.com/gsoultan/panmail/internal/whatsapp/usecases"
	"github.com/gsoultan/panmail/pkg/auth"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"
	"github.com/gsoultan/panmail/pkg/tracking"
	"github.com/gsoultan/panmail/web"
	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
	_ "modernc.org/sqlite"
)

const (
	defaultPort = "8080"

	// Server limits. An email gateway is internet-facing, so a connection that
	// never finishes must not be able to hold a slot open forever.
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 60 * time.Second
	writeTimeout      = 120 * time.Second
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 1 << 20 // 1 MiB

	// The largest RPC body accepted, before any handler runs.
	//
	// Sized for the biggest thing anyone legitimately sends: a message whose
	// attachments come to emailusecases.MaxAttachmentBytes, plus the base64
	// expansion of about a third that protojson applies to them, plus the body
	// and headers. Comfortably above a real email and far below what it takes
	// to exhaust a process.
	maxRPCRequestBytes = 48 << 20 // 48 MiB

	// How long to wait before bringing a panicked worker back, doubling up to
	// the maximum. Short at first because the common cause is transient and
	// mail is stopped meanwhile; bounded because a worker that panics on every
	// pass must not become a busy loop writing stack traces.
	workerRestartDelay    = time.Second
	workerRestartMaxDelay = time.Minute
)

func (m *multiHandler) WithGroup(name string) slog.Handler {
	newHandlers := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		newHandlers[i] = h.WithGroup(name)
	}
	return &multiHandler{handlers: newHandlers}
}

type multiHandler struct {
	handlers []slog.Handler
}

func (m *multiHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, h := range m.handlers {
		if h.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (m *multiHandler) Handle(ctx context.Context, record slog.Record) error {
	for _, h := range m.handlers {
		if h.Enabled(ctx, record.Level) {
			_ = h.Handle(ctx, record)
		}
	}
	return nil
}

func (m *multiHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	newHandlers := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		newHandlers[i] = h.WithAttrs(attrs)
	}
	return &multiHandler{handlers: newHandlers}
}

var (
	Version = "development"
)

func main() {
	// Before anything: net/http/pprof registered its handlers on the default
	// mux when this package was imported. See discardDefaultMux.
	discardDefaultMux()

	// Check for build command before parsing other flags
	if len(os.Args) > 1 && os.Args[1] == "build" {
		handleBuildCommand()
		return
	}

	// An explicit operator action rather than something that happens on
	// startup. Rewriting every stored credential is not a thing a process
	// should do because it happened to restart with a new environment
	// variable — the operator needs to choose the moment, and to see the
	// result.
	if len(os.Args) > 1 && os.Args[1] == "rotate-secrets" {
		handleRotateSecretsCommand()
		return
	}

	if len(os.Args) > 1 && os.Args[1] == "backup" {
		handleBackupCommand()
		return
	}

	// Installs a newer release. Run as root by panmail-update.service when the
	// console asks for an update, or by an operator. See internal/update.
	if len(os.Args) > 1 && os.Args[1] == "self-update" {
		handleSelfUpdateCommand()
		return
	}

	// Recovery for a locked-out administrator. See handleResetPasswordCommand.
	if len(os.Args) > 1 && os.Args[1] == "reset-password" {
		handleResetPasswordCommand()
		return
	}

	// Parse flags for server mode
	builtUIFlag := flag.Bool("built-ui", false, "Serve the built UI (embedded or from web/dist)")
	configFlag := flag.String("config", "", "Path to configuration file")
	logDirFlag := flag.String("log-dir", "logs.db", "Directory for logs database")
	eventDirFlag := flag.String("event-dir", "events.db", "Directory for events database")
	inboundDirFlag := flag.String("inbound-dir", "inbound.db", "Directory for inbound database")
	versionFlag := flag.Bool("version", false, "Show version and exit")

	// Every instance polls and holds an IDLE connection per inbound provider,
	// so N replicas mean N connections against each mailbox — and mail accounts
	// commonly cap those well below the number of gateways someone might run.
	//
	// Defaults to on, because the alternative is a deployment that silently
	// stops receiving mail when the flag is forgotten. Turn it off on the
	// replicas that only need to send.
	//
	// Running it on more than one instance is correct rather than merely
	// tolerable: inbound identifies a message by its own Message-ID, so
	// whichever connection sees it first wins and the rest are no-ops. This is
	// about the connection count, not about correctness.
	// Step two of docs/design/0002-shared-event-store.md: write delivery events
	// to the shared database as well as to this instance's Pebble store, so the
	// two can be compared under real traffic. Nothing reads the shared copy.
	//
	// Off by default, because a flag that changes what a deployment writes
	// should be chosen rather than inherited. Turning it on cannot affect
	// sending: the writer never blocks and never returns an error.
	shadowEventsFlag := flag.Bool("shadow-events", false,
		"Also write delivery events to the shared database (see docs/design/0002-shared-event-store.md)")

	// Step three: read them from there too. Implies -shadow-events, because a
	// store that is read but not written is empty.
	//
	// Separate from the shadow flag rather than replacing it, so the sequencing
	// in the design doc survives contact with a real deployment: run with the
	// shadow on, compare, and only then turn this on. Turning it off again is a
	// restart, and Pebble still has everything because it is still written.
	sharedEventsFlag := flag.Bool("shared-events", false,
		"Read delivery events and stored messages from the shared database (implies -shadow-events)")

	// The last step, and the only one a restart does not undo.
	//
	// While the local store is still written, reverting to it is a restart,
	// because it has everything. Setting this leaves a hole exactly as wide as
	// the time it was on. Requires -shared-events: stopping the local writes
	// while still reading from there would show an empty dashboard.
	stopLocalEventsFlag := flag.Bool("stop-local-events", false,
		"Stop writing delivery events to this instance's Pebble store. Requires -shared-events, and cannot be undone by a restart")

	inboundFlag := flag.Bool("inbound", true,
		"Receive mail on this instance (IMAP poll and IDLE). Set -inbound=false on send-only replicas")
	// Loopback by default. Queue depths and send volumes are operational
	// detail, and this gateway is internet-facing — serving them from the same
	// listener as the API would publish them to anyone who asked. A scraper
	// runs alongside, or an operator forwards the port deliberately.
	metricsAddrFlag := flag.String("metrics-addr", "127.0.0.1:9090",
		"Address for the Prometheus metrics listener; empty to disable")
	// Off by default. SMTP submission is a second way into the send pipeline,
	// for applications that already speak SMTP and would otherwise need the
	// RPC client; an operator who has not asked for it should not be running
	// an open port for it.
	smtpAddrFlag := flag.String("smtp-addr", "",
		"Address for the SMTP submission listener; empty to disable")
	// TLS is how the API key a client sends as its password stays private.
	smtpTLSCertFlag := flag.String("smtp-tls-cert", "",
		"Certificate for the SMTP submission listener (enables STARTTLS)")
	smtpTLSKeyFlag := flag.String("smtp-tls-key", "",
		"Private key for the SMTP submission listener")
	// An API key is a tenant's whole sending authority. Sending it in the
	// clear is defensible only where the hop is already private, so it takes
	// an explicit flag rather than being what happens when TLS is unset.
	smtpAllowInsecureFlag := flag.Bool("smtp-allow-insecure-auth", false,
		"Permit SMTP AUTH without TLS; only for a listener on loopback or a private network")
	// How fast a listener change made on one gateway reaches the others, and
	// how long a listener that died on its own stays dead. Configurable
	// because the two costs scale differently: the settings read is per
	// gateway per interval, so a large fleet pays for a short one, while the
	// propagation delay it buys is the same at any size.
	// How long readiness reports not-ready before the listener closes, so a
	// load balancer stops routing here before anything is refused. Comes out
	// of the 25s shutdown budget; see shutdown.go.
	shutdownDelayFlag := flag.Duration("shutdown-delay", defaultPreStopDelay,
		"How long to report not-ready before closing the listener on shutdown; 0 to close at once")
	smtpReconcileIntervalFlag := flag.Duration("smtp-reconcile-interval", smtpusecases.DefaultReconcileInterval,
		"How often to re-read the stored SMTP submission configuration; ignored when --smtp-addr is set")
	// Off by default: a self-hosted gateway posting to a service on its own
	// network is the ordinary case, and refusing that would break it. On a
	// gateway that hosts tenants who do not run the network, a webhook URL is
	// otherwise a way to make the gateway POST to anything the operator can
	// reach. A flag rather than a setting because it is the operator's call,
	// not a tenant administrator's, and has to hold on every instance.
	webhookBlockPrivateFlag := flag.Bool("webhook-block-private-targets", false,
		"Refuse outbound webhooks to private, loopback, link-local, CGNAT, multicast and unspecified addresses (checked when the connection is made, and when a subscription is saved)")
	// On by default so an administrator learns about a release (often a
	// security fix) without having to go looking. Off for a gateway that must
	// not call out to GitHub, such as one with no route to the internet.
	updateCheckFlag := flag.Bool("update-check", true,
		"Check GitHub for newer Panmail releases and show them on the About page")
	updateIntervalFlag := flag.Duration("update-check-interval", update.DefaultInterval,
		"How often to check for a newer release")
	installMethodFlag := flag.String("install-method", "auto",
		"How this copy was installed (auto, deb, rpm, docker, kubernetes, binary); decides how it can be updated")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("Panmail Gateway v%s\n", Version)
		return
	}

	if *configFlag != "" {
		config.SetConfigPath(*configFlag)
	}

	// Ensure UI is built if --built-ui is passed and we're in dev mode (not embedded)
	if *builtUIFlag && !web.IsBuiltUI {
		slog.Info("Building UI to ensure it's updated...")
		buildUI("development")
	}

	// 1. Setup Logging (Pebble + Stdout)
	logStore, err := logging.NewPebbleStore(*logDirFlag)
	if err != nil {
		fmt.Printf("failed to open log store: %v\n", err)
		os.Exit(1)
	}
	defer logStore.Close()

	pebbleHandler := logging.NewPebbleHandler(logStore, slog.LevelInfo)
	stdoutHandler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})

	// Multi-handler
	handler := &multiHandler{handlers: []slog.Handler{stdoutHandler, pebbleHandler}}
	slog.SetDefault(slog.New(handler))

	logService := logging.NewService(logStore)

	// 2. Setup DB Connection Manager
	conn := db.NewConnection(nil)

	// Try to load config from ~/.panmail/db_config.yaml
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load configuration", "error", err)
	}

	if cfg != nil {
		// Fatal, unlike before setup: a configured gateway without its database
		// can do nothing, and exiting is what gets it restarted. See boot.go.
		if err := openConfiguredDatabase(cfg.Database, conn, db.Connect, migrate, defaultBootRetry()); err != nil {
			slog.Error("refusing to start", "error", err)
			os.Exit(1)
		}
	} else {
		slog.Info("First run detected: no configuration found. Waiting for setup.")
	}

	// 3. Initialize Auth
	swappableTokenMaker := auth.NewSwappableTokenMaker(nil)
	if cfg != nil && cfg.Auth.SymmetricKey != "" {
		maker, err := auth.NewPasetoMaker(cfg.Auth.SymmetricKey)
		if err != nil {
			slog.Error("failed to initialize paseto maker", "error", err)
		} else {
			swappableTokenMaker.SetMaker(maker)
		}
	}

	// 3b. Derive the data encryption key for stored credentials. It is kept
	// separate from the token signing key so the two can be rotated and
	// compromised independently.
	//
	// Before setup there is no config to keep a key in, so one is chosen now
	// and setup persists it. Building the keyring only once a config existed
	// left every store wired below without one until the next restart, and
	// the first provider saved after the setup wizard was refused.
	var dataKey, setupDataKey string
	if cfg != nil {
		dataKey, err = config.EnsureDataKey(cfg)
	} else {
		dataKey, setupDataKey, err = config.FirstRunDataKey()
	}
	if err != nil {
		slog.Error("failed to resolve the data encryption key", "error", err)
		os.Exit(1)
	}
	// Retired keys are decrypt-only, so values written before a rotation
	// stay readable while they are moved across. Without them a key can
	// never be replaced: reading what the old key wrote needs the old key.
	retired := config.RetiredDataKeys(cfg)
	keyring, err := secrets.NewKeyring(dataKey, retired...)
	if err != nil {
		slog.Error("failed to initialize the data encryption keyring", "error", err)
		os.Exit(1)
	}
	if len(retired) > 0 {
		slog.Info("secret key rotation in progress",
			"primary_key", keyring.PrimaryKeyID(), "retired_keys", len(retired))
	}

	// Tracking links are signed so recorded opens and clicks can be trusted
	// and the click endpoint cannot be used as an open redirect.
	trackingSigner, err := newTrackingSigner(cfg)
	if err != nil {
		slog.Error("failed to initialize the tracking link signer", "error", err)
		os.Exit(1)
	}

	// 4. Setup Layered Architecture
	providerRepo := postgres.NewStore(conn, keyring)
	userRepo := authstores.NewStore(conn)
	membershipRepo := authstores.NewMembershipStore(conn)
	tenantRepo := tenantstores.NewStore(conn)
	apiKeyRepo := authstores.NewApiKeyStore(conn)
	templateRepo := templatestores.NewStore(conn)
	suppressionRepo := suppressionstores.NewStore(conn)
	outboxRepo := emailstores.NewOutboxStore(conn)
	webhookRepo := webhookstores.NewStore(conn, keyring)

	// The settings an administrator edits live in the database, not in
	// config.yaml, so that a save on one instance is what every instance
	// enforces. seedSettingsFromConfig carries an upgrading deployment's
	// existing values across the first time it starts.
	settingsRepo := settingsstores.NewStore(conn)
	seedSettingsFromConfig(settingsRepo, cfg)

	// Published to the two readers on the send path — tracking links need the
	// base URL, deferrals need the retry pattern — so neither queries the
	// database per message. Refreshed on a timer, which is what carries a
	// change to the instances that did not serve the save.
	settingsProvider := systemsettings.NewProvider(settingsRepo, 0)
	if err := settingsProvider.Refresh(context.Background()); err != nil {
		// Not fatal: the defaults are serviceable and the refresh loop retries.
		// Fatal here would mean a settings row that is briefly unreadable stops
		// a gateway from booting at all.
		slog.Warn("could not read system settings at startup; using defaults until the first refresh", "error", err)
	}
	eventRepo, err := eventstores.NewStore(*eventDirFlag)
	if err != nil {
		slog.Error("failed to open event store", "error", err)
		os.Exit(1)
	}
	// Closed through a closure rather than `defer eventRepo.Close()`, because a
	// deferred method call evaluates its receiver immediately: it would capture
	// the Pebble store and keep closing that after the wrapping below replaces
	// eventRepo. The composite's Close is what stops the writer and flushes what
	// it is still holding, so binding the old value would silently drop the last
	// batch of events on every shutdown.
	defer func() { _ = eventRepo.Close() }()

	// Refusing rather than quietly ignoring it: an operator who set this meant
	// to stop the local writes, and starting without doing so would leave them
	// believing a migration had happened that had not.
	if *stopLocalEventsFlag && !*sharedEventsFlag {
		slog.Error("-stop-local-events requires -shared-events",
			"note", "stopping the local writes while still reading from there would serve an empty dashboard")
		os.Exit(1)
	}

	// Wired here, immediately after the local store is opened and before
	// anything takes a reference to it, so every reader and writer below gets
	// the same repository.
	var shadowEvents *eventpostgres.Writer
	switch {
	case *sharedEventsFlag:
		// Step three. Events and stored messages come from the shared database;
		// archives and resource metrics stay local, because a file on this
		// disk and a measurement of this process mean nothing pooled.
		shadowEvents = eventpostgres.NewWriter(conn)
		shared := eventpostgres.NewStore(conn, eventRepo, shadowEvents)
		if *stopLocalEventsFlag {
			shared = shared.WithoutLocalWrites()
			slog.Warn("delivery events are no longer written to this instance's local store",
				"note", "a revert to local reads will be missing everything written from now on")
		}
		eventRepo = shared
		slog.Info("delivery events and stored messages are read from the shared database",
			"note", "archives and resource metrics remain local to this instance")

	case *shadowEventsFlag:
		// Step two. Written to both, read from Pebble.
		//
		// The shadow is the whole Store, not just the event writer: it has to
		// cover stored bodies as well, or the shared store ends up with every
		// timeline and no message content, and step three produces a working
		// dashboard with a blank Content tab.
		shadowEvents = eventpostgres.NewWriter(conn)
		eventRepo = eventrepos.WithShadow(eventRepo,
			eventpostgres.NewShadow(conn, eventRepo, shadowEvents))
		slog.Info("delivery events are being written to the shared database as well",
			"note", "nothing reads them yet; compare panmail_event_shadow_written_total with the dashboard's own counts")
	}

	inboundRepo, err := inboundstores.NewStore(*inboundDirFlag)
	if err != nil {
		slog.Error("failed to open inbound store", "error", err)
		os.Exit(1)
	}
	defer inboundRepo.Close()

	providerFactory := providerusecases.NewProviderFactory()

	manageProvidersUsecase := providerusecases.NewManageProvidersUsecase(providerRepo, providerFactory)
	domainHealthUsecase := providerusecases.NewDomainHealthUsecase(providerRepo)
	emailProviderService := providerservices.NewEmailProviderService(manageProvidersUsecase, domainHealthUsecase)

	manageTemplatesUsecase := templateusecases.NewManageTemplatesUsecase(templateRepo)
	templateService := templateservices.NewTemplateService(manageTemplatesUsecase)

	manageSuppressionsUsecase := suppressionusecases.NewManageSuppressionsUsecase(suppressionRepo)
	suppressionService := suppressionservices.NewSuppressionService(manageSuppressionsUsecase)

	filterRuleStore := emailfilterpostgres.NewRuleStore(conn)
	filterQuarantineStore := emailfilterpostgres.NewQuarantineStore(conn)
	var webhookOptions []webhookusecases.Option
	if *webhookBlockPrivateFlag {
		webhookOptions = append(webhookOptions, webhookusecases.RestrictTargets(nil))
	}
	webhookUsecase := webhookusecases.NewWebhookUsecase(webhookRepo, webhookOptions...)
	webhookTester := webhookworker.NewTester()
	if *webhookBlockPrivateFlag {
		webhookTester.RestrictEgress()
	}
	webhookService := webhookservices.NewWebhookService(webhookUsecase, webhookservices.WithTester(webhookTester))

	// Background work runs under a context this process controls, so shutdown
	// can stop the workers before the stores they write to are closed.
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	var workers sync.WaitGroup

	// Persisted rather than buffered. The previous worker held an in-memory
	// channel and lost notifications three ways — a failing endpoint, a full
	// queue, a restart — which for the mechanism that tells a tenant their mail
	// bounced is silent, unrecoverable loss.
	webhookDeliveryRepo := webhookstores.NewDeliveryStore(conn)
	outboundWebhookWorker := webhookworker.NewDurableWorker(webhookDeliveryRepo, webhookUsecase)
	if *webhookBlockPrivateFlag {
		outboundWebhookWorker.RestrictEgress()
		slog.Info("outbound webhooks are restricted to public addresses")
	}

	// After the webhook worker, because a held message notifies the tenant and
	// a hold nobody is told about is a message that quietly expires unreviewed.
	// One notifier for the whole lifecycle: held, released, rejected, expired.
	filterNotifier := emailfilterservices.NewQuarantineNotifier(outboundWebhookWorker)
	filterScreener := emailfilter.NewScreener(filterRuleStore, filterQuarantineStore, 0,
		filterNotifier)
	runWorker(&workers, workerCtx, "outbound-webhooks", func() { outboundWebhookWorker.Start(workerCtx) })

	processEventUsecase := eventusecases.NewProcessEventUsecase(eventRepo, inboundRepo, outboxRepo, providerRepo, outboundWebhookWorker)
	if lifecycle, ok := processEventUsecase.(eventusecases.Lifecycle); ok {
		// Deferred after the event store's Close, so it runs before it: the
		// tracker samples into that store.
		defer func() { _ = lifecycle.Close() }()
		if sized, ok := logStore.(eventusecases.DiskUsageSource); ok {
			lifecycle.AddDiskUsageSource(sized)
		}
	}
	// Stored message bodies are masked on the way out of the API, at whatever
	// level the settings page currently says. Read through the provider so a
	// change reaches every instance on its next refresh rather than at restart.
	processEventUsecase.SetRedactionSource(settingsProvider)
	// A hard bounce or a spam complaint suppresses the address wherever it
	// arrives from -- an ESP webhook, an SMTP failure, or a DSN that came back
	// as inbound mail. Without this the event is recorded and the next send
	// goes out anyway, which is how a sender reputation erodes quietly.
	processEventUsecase.SetSuppressor(manageSuppressionsUsecase)
	// What each provider answered to a send, for the send's details, on every
	// channel. Written behind the sends, never in their way.
	responseStore := responses.NewStore(conn)
	responseRecorder := responses.NewRecorder(responseStore)
	runWorker(&workers, workerCtx, "provider-responses", func() { responseRecorder.Start(workerCtx) })

	eventService := eventservices.NewEventService(processEventUsecase, responseStore)
	webhookHandler := eventhttp.NewWebhookHandler(processEventUsecase, providerRepo).WithResponses(responseRecorder)

	inboundUsecase := inboundusecases.NewInboundUsecase(inboundRepo, processEventUsecase, outboundWebhookWorker)
	if screenable, ok := inboundUsecase.(interface {
		WithScreener(emailfilter.Screener) inboundusecases.InboundUsecase
	}); ok {
		inboundUsecase = screenable.WithScreener(filterScreener)
	}
	// A delivery report read from a tenant's mailbox is believed only when it
	// quotes back the reference the send path signed with this key.
	if verifying, ok := inboundUsecase.(interface {
		WithBounceSigner(*tracking.Signer) inboundusecases.InboundUsecase
	}); ok {
		inboundUsecase = verifying.WithBounceSigner(trackingSigner)
	}
	inboundService := inboundservices.NewInboundService(inboundUsecase)
	// Receipts live in the shared database rather than beside the mail, so a
	// provider's retry is recognised whichever instance it lands on.
	inboundReceipts := inboundpostgres.NewReceiptStore(conn)
	inboundWebhookHandler := inboundhttp.NewWebhookHandler(inboundUsecase, providerRepo).WithReceipts(inboundReceipts)

	warnIfUnsubscribeLinksWillNotWork(settingsProvider.BaseURL())
	// One limiter shared by the API path and the outbox worker, so a tenant
	// cannot get twice its allowance by using both. Its state is per process;
	// see the package comment for what that means for a multi-instance
	// deployment.
	sendLimiter := ratelimit.New()
	tenantUsecase := tenantusecases.NewTenantUsecase(tenantRepo, sendLimiter)
	templateRenderer := emailusecases.NewTemplateRenderer()

	// Sent copies: filing a copy of a message in its sender's Sent folder, as
	// each tenant's setting says. The worker is supervised like the rest; the
	// queue wakes it for each copy so one is filed seconds after the send.
	sentCopyRepo := sentcopystores.NewStore(conn, keyring)
	sentCopyWorker := sentcopyusecases.NewWorker(sentCopyRepo, &sentcopyusecases.IMAPAppender{}, providerRepo, providerFactory)
	sentCopyQueue := sentcopyusecases.NewQueue(sentCopyRepo, sentCopyWorker)
	sentCopyService := sentcopyservices.NewSentCopyService(sentcopyusecases.NewSettings(sentCopyRepo, keyring != nil))
	runWorker(&workers, workerCtx, "sent-copies", func() { sentCopyWorker.Start(workerCtx) })

	// Push: FCM delivery. Its queue is its own table, its worker sends,
	// retries, pauses a provider whose credentials fail and resumes it when a
	// probe passes, and raises the PUSH_* and PROVIDER_* webhooks.
	pushRepo := pushstores.NewStore(conn, keyring)
	pushGateway := pushusecases.NewGateway()
	pushWorker := pushusecases.NewWorker(pushRepo, pushGateway, outboundWebhookWorker,
		pushusecases.Subscribed(webhookUsecase.ListActiveByEvent))
	pushWorker.SetResponses(responseRecorder)
	pushes := pushusecases.NewPushes(pushRepo, pushWorker, pushGateway)
	pushes.SetResponses(responseStore)
	pushService := pushservices.NewPushService(
		pushusecases.NewProviders(pushRepo, pushWorker, pushGateway, keyring != nil), pushes)
	if lifecycle, ok := processEventUsecase.(eventusecases.Lifecycle); ok {
		// The dashboard's live rate counts push sends beside email.
		lifecycle.SetPushAttemptsSource(pushWorker.Counters().TakeAttempts)
	}
	runWorker(&workers, workerCtx, "push", func() { pushWorker.Start(workerCtx) })

	// WhatsApp through Qontak, Meta's Cloud API or Twilio. Direct sends queue
	// per recipient and are paced to the provider's rate; bulk sends upload a
	// Qontak contact list and make one broadcast. Qontak's, Meta's and Twilio's webhooks arrive at
	// /hooks/whatsapp/.
	whatsappRepo := whatsappstores.NewStore(conn, keyring)
	whatsappGateway := whatsappusecases.NewGateway()
	whatsappSubscribed := whatsappusecases.Subscribed(webhookUsecase.ListActiveByEvent)
	whatsappWorker := whatsappusecases.NewWorker(whatsappRepo, whatsappGateway, outboundWebhookWorker, whatsappSubscribed)
	whatsappInbox := whatsappusecases.NewInbox(whatsappRepo, whatsappGateway, outboundWebhookWorker, whatsappSubscribed)
	// Twilio signs the URL it called and takes a status URL per message:
	// both need the gateway's public address.
	whatsappWorker.SetPublicURL(settingsProvider.BaseURL)
	whatsappInbox.SetPublicURL(settingsProvider.BaseURL)
	whatsappWorker.SetResponses(responseRecorder)
	whatsappInbox.SetResponses(responseRecorder)
	whatsappSends := whatsappusecases.NewSends(whatsappRepo, whatsappWorker)
	whatsappSends.SetResponses(responseStore)
	whatsappService := whatsappservices.NewWhatsAppService(
		whatsappusecases.NewProviders(whatsappRepo, whatsappGateway, whatsappWorker, keyring != nil, settingsProvider.BaseURL),
		whatsappusecases.NewTemplates(whatsappRepo, whatsappGateway),
		whatsappSends,
		whatsappInbox)
	whatsappWebhookHandler := whatsapphttp.NewWebhookHandler(whatsappInbox)
	runWorker(&workers, workerCtx, "whatsapp", func() { whatsappWorker.Start(workerCtx) })

	// Telegram bots. Sends queue per chat and are paced to the bot's rate;
	// the bots' updates arrive at /hooks/telegram/ once a webhook is
	// connected, which needs the gateway's public https address.
	telegramRepo := telegramstores.NewStore(conn, keyring)
	telegramGateway := telegramusecases.NewGateway()
	telegramSubscribed := telegramusecases.Subscribed(webhookUsecase.ListActiveByEvent)
	telegramWorker := telegramusecases.NewWorker(telegramRepo, telegramGateway, outboundWebhookWorker, telegramSubscribed)
	telegramInbox := telegramusecases.NewInbox(telegramRepo, telegramGateway, telegramWorker, outboundWebhookWorker, telegramSubscribed)
	telegramWorker.SetResponses(responseRecorder)
	telegramSends := telegramusecases.NewSends(telegramRepo, telegramWorker)
	telegramSends.SetResponses(responseStore)
	telegramService := telegramservices.NewTelegramService(
		telegramusecases.NewBots(telegramRepo, telegramGateway, telegramWorker, keyring != nil, settingsProvider.BaseURL),
		telegramSends,
		telegramInbox)
	telegramWebhookHandler := telegramhttp.NewWebhookHandler(telegramInbox)
	runWorker(&workers, workerCtx, "telegram", func() { telegramWorker.Start(workerCtx) })

	sendEmailUsecase := emailusecases.NewSendEmailUsecase(emailusecases.SendEmailDeps{
		ProviderRepo:    providerRepo,
		TemplateRepo:    templateRepo,
		SuppressionRepo: suppressionRepo,
		OutboxRepo:      outboxRepo,
		EventUsecase:    processEventUsecase,
		ProviderFactory: providerFactory,
		Renderer:        templateRenderer,
		BaseURLSource:   settingsProvider,
		TrackingSigner:  trackingSigner,
		Limiter:         sendLimiter,
		SendLimits:      emailusecases.NewTenantSendLimits(tenantUsecase),
		Screener:        filterScreener,
		SentCopies:      sentCopyQueue,
		Responses:       responseRecorder,
	})
	emailService := emailservices.NewEmailService(sendEmailUsecase)

	queueWorker := emailusecases.NewQueueWorker(outboxRepo, sendEmailUsecase, manageSuppressionsUsecase, tenantUsecase, 5*time.Second)
	queueWorker.SetRetryPatternSource(settingsProvider)
	sendEmailUsecase.RegisterQueueWorker(queueWorker)

	// Built here rather than above because releasing a held message has to be
	// able to wake the worker, and the worker does not exist until now.
	heldReleaser := emailusecases.NewHeldReleaser(outboxRepo, queueWorker)
	filterReviewer := emailfilter.NewReviewer(
		filterQuarantineStore,
		heldReleaser,
		inboundusecases.NewHeldReleaser(inboundRepo, outboundWebhookWorker),
		filterNotifier,
	)
	emailFilterService := emailfilterservices.NewService(filterRuleStore, filterQuarantineStore, filterReviewer)
	runWorker(&workers, workerCtx, "outbox-queue", func() { queueWorker.Start(workerCtx) })

	// Re-reads the settings row so a change saved on another instance reaches
	// this one's send path. Supervised like the rest: if it stopped, this
	// gateway would go on serving the values it happened to hold at boot, and
	// no health check can see that.
	runWorker(&workers, workerCtx, "settings-refresh", func() { settingsProvider.Start(workerCtx) })

	// Release checks, and in automatic mode the request that installs one.
	updateChecker := newUpdateChecker(*updateCheckFlag, *updateIntervalFlag, *installMethodFlag, settingsProvider)
	runWorker(&workers, workerCtx, "update-check", func() { updateChecker.Start(workerCtx) })

	// The shadow writer's own loop. Supervised like the rest: if it stopped,
	// the shared table would quietly stop filling while Pebble kept working,
	// and the comparison this step exists for would silently be measuring
	// nothing.
	if shadowEvents != nil {
		runWorker(&workers, workerCtx, "event-shadow", func() { shadowEvents.Start(workerCtx) })
	}

	// One worker owns every retention. It reads the configuration on each pass
	// and hands the outbox and webhook queues their own cutoffs, so all seven
	// policies come from the settings page and a change applies without a
	// restart. Started last because it needs the workers it configures.
	//
	// The quarantine sweeper is given the outbox releaser, so an expired hold's
	// payload is discarded rather than left in the outbox for good.
	filterExpiry := emailfilter.NewExpirySweeper(filterQuarantineStore, filterNotifier, heldReleaser)
	retentionWorker := retention.NewWorker(retention.Deps{
		// The repository rather than the provider. A pass runs immediately
		// after a save, and the provider is a snapshot up to a refresh
		// interval old — reading that would apply the previous policy and
		// then wait a day to notice.
		Settings: settingsRepo,
		Events:   eventRepo,
		Logs:     logStore,
		Inbound:  inboundRepo,
		Outbox:   queueWorker,
		Webhooks: outboundWebhookWorker,
		// Pruned on a fixed horizon, not the inbound policy: see
		// retention.InboundReceiptDays.
		InboundReceipts: inboundReceipts,
		EmailResponses:  responseStore.Pruner(responses.ChannelEmail),
		ChatResponses:   responseStore.Pruner(responses.ChannelWhatsApp, responses.ChannelTelegram, responses.ChannelPush),
		// The sweeper rather than the store: it announces each expiry to the
		// tenant's subscribers and hands retention back the count it wants.
		Quarantine: filterExpiry,
		// The same sweeper: decided reviews and the held payloads nothing
		// discarded are pruned on the quarantine policy.
		QuarantineHistory: filterExpiry,
		Screener:          filterScreener,
	})
	runWorker(&workers, workerCtx, "retention", func() { retentionWorker.Start(workerCtx) })

	// Say which classes are set to keep data forever.
	//
	// Every one of those defaults is deliberate: panmail holds the only copy of
	// a received message or an archive, so a version bump must never start
	// deleting them. The cost is that a deployment can run for months before
	// anyone discovers that "forever" was a default rather than a decision, and
	// by then the volume is the thing telling them.
	//
	// At startup, once, naming the fields. Not a warning — nothing is wrong —
	// and not repeated, because a line that appears every pass is a line people
	// filter out.
	warnAboutUnboundedRetention(settingsRepo)

	settingsUsecase := settingsusecases.NewSettingsUsecase(settingsRepo, retentionWorker, settingsProvider)
	// settingsService is built further down, once the SMTP submission usecase
	// it reports through exists: that one needs the API-key and send usecases,
	// which are not constructed until the transports are wired.

	// The stored message is what lets a link survive the key that signed it.
	// Without this lookup a rotation, or a restore that brought the database but
	// not the config, strands every link already delivered on a 403 forever.
	trackingHandler := eventhttp.NewTrackingHandler(processEventUsecase, trackingSigner).
		WithSentMessages(eventRepo)

	// One-click unsubscribe (RFC 8058), which Gmail and Yahoo require from bulk
	// senders. It suppresses on POST and only shows a confirmation page on GET —
	// link scanners fetch every URL in a message, so a GET that acted would
	// unsubscribe recipients who never clicked.
	unsubscribeHandler := eventhttp.NewUnsubscribeHandler(
		manageSuppressionsUsecase, processEventUsecase, trackingSigner)

	// Declared out here only so the IDLE gauge below can see it. Nil when
	// inbound is off, and the gauge is then not registered at all.
	var idleSupervisor *inboundworker.IdleSupervisor
	if *inboundFlag {
		poller := inboundworker.NewPoller(tenantRepo, providerRepo, inboundUsecase, providerFactory, 30*time.Second)
		runWorker(&workers, workerCtx, "inbound-poller", func() { poller.Start(workerCtx) })

		// IDLE alongside the poll, not instead of it. A hung IDLE is silent — the
		// connection looks open, the server has nothing to say, and inbound stops
		// with nothing in the logs — so the poll stays as the floor under it.
		// Delivering the same message twice is harmless: inbound processing
		// identifies a message by its own Message-ID, so whichever path sees it
		// first wins and the other is a no-op.
		idleSupervisor = inboundworker.NewIdleSupervisor(poller)
		runWorker(&workers, workerCtx, "inbound-idle", func() { idleSupervisor.Start(workerCtx) })
	} else {
		// Said out loud, because "no mail is arriving" is otherwise a silent
		// symptom with no line in the log to explain it — and the operator
		// reading that log is usually not the one who set the flag.
		slog.Info("inbound receiving is disabled on this instance",
			"flag", "-inbound=false",
			"note", "the /inbound/ webhook endpoint still accepts deliveries")
	}

	// What an operator needs to see. Every failure this system has is a quiet
	// one — a stalled outbox still answers 200, a webhook queue that stops
	// draining looks like one with nothing to do, a hung IMAP connection keeps
	// the process healthy — so the depth and, more importantly, the *age* of
	// each queue are published for scraping.
	metrics, err := observability.New()
	if err != nil {
		slog.Error("failed to set up metrics", "error", err)
		os.Exit(1)
	}
	// Installing the global provider is what makes gsmail's own send and
	// receive instrumentation appear; otelgs measures into otel.Meter(...) and
	// was until now recording into a no-op.
	metrics.SetGlobal()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = metrics.Shutdown(shutdownCtx)
	}()

	queueStats := func(read func(context.Context) (int64, time.Time, error)) observability.QueueSource {
		return func(ctx context.Context) (observability.QueueStats, error) {
			pending, oldest, err := read(ctx)
			if err != nil {
				return observability.QueueStats{}, err
			}
			stats := observability.QueueStats{Pending: pending}
			// An empty queue has no oldest item; reporting the age of a
			// sentinel timestamp would look like a very old backlog.
			if pending > 0 && !oldest.IsZero() {
				stats.Oldest = time.Since(oldest)
			}
			return stats, nil
		}
	}

	if err := metrics.ObserveQueue("outbox", "Messages accepted but not yet delivered",
		queueStats(outboxRepo.Stats)); err != nil {
		slog.Error("failed to register outbox metrics", "error", err)
	}
	if err := metrics.ObserveQueue("webhook_deliveries", "Notifications owed to tenant endpoints",
		queueStats(webhookDeliveryRepo.Stats)); err != nil {
		slog.Error("failed to register webhook metrics", "error", err)
	}
	// Zero open sessions while IMAP providers are configured is the signal that
	// inbound has silently stopped.
	//
	// Which is exactly why a send-only replica must not publish this at all.
	// Publishing zero there would look identical to the failure the gauge
	// exists to catch, and an alert on "no sessions while providers are
	// configured" would fire on every instance that was told not to receive.
	// Absent is the honest answer; see the note on gauges in docs/scaling.md.
	if idleSupervisor != nil {
		if err := metrics.ObserveGauge("imap_idle_sessions", "Open IMAP IDLE connections",
			func() int64 { return int64(idleSupervisor.Sessions()) }); err != nil {
			slog.Error("failed to register idle metrics", "error", err)
		}
	}

	// What the shadow writer has done, which is what makes step two a
	// comparison rather than a hope.
	//
	// written is the number to hold against the dashboard's own counts.
	// dropped and failed are the two ways they can legitimately differ:
	// dropped means the buffer filled and the send path declined to wait,
	// failed means the database refused a batch. Both are expected to be zero,
	// and a non-zero value is the explanation for a gap rather than a bug in
	// the comparison.
	if shadowEvents != nil {
		for name, read := range map[string]func() int64{
			"event_shadow_written_total": func() int64 { w, _, _ := shadowEvents.Stats(); return w },
			"event_shadow_dropped_total": func() int64 { _, d, _ := shadowEvents.Stats(); return d },
			"event_shadow_failed_total":  func() int64 { _, _, f := shadowEvents.Stats(); return f },
		} {
			if err := metrics.ObserveGauge(name, "Delivery events written to the shared store", read); err != nil {
				slog.Error("failed to register event shadow metric", "error", err, "metric", name)
			}
		}
	}

	// How much disk each store is holding.
	//
	// This is the number that decides whether a deployment survives its own
	// volume. Most retention classes default to keeping data forever, and that
	// default is right — a version bump must not start deleting what nobody
	// agreed to lose — but it means growth is the normal case rather than a
	// fault. A measured 4.7 KB per message across events and app logs is
	// roughly 4.7 GB per million, so the only honest protection is a number an
	// operator can alert on before the volume runs out.
	//
	// Alert on the rate, not the size: a store that is large because retention
	// is deliberately off looks identical to one filling up, and only the slope
	// tells them apart.
	// Asserted rather than declared on the repository interfaces, so reporting
	// a size stays an optional capability: a store backed by something other
	// than Pebble simply does not publish one, and no test double has to grow a
	// method it has no use for.
	for name, repo := range map[string]any{
		"events":  eventRepo,
		"logs":    logStore,
		"inbound": inboundRepo,
	} {
		sized, ok := repo.(interface{ DiskUsage() int64 })
		if !ok {
			continue
		}
		if err := metrics.ObserveGauge("store_bytes_"+name,
			"Disk held by the "+name+" store", sized.DiskUsage); err != nil {
			slog.Error("failed to register store size metric", "error", err, "store", name)
		}
	}

	// Retention is a background pass nobody watches, so the failure that costs
	// an operator their disk is not a bad deletion — it is the pass quietly
	// ceasing to happen. Before the first pass this measures from process
	// start, so "has not run in 48 hours" also fires for a gateway where it
	// never ran at all.
	if err := metrics.ObserveGauge("retention_last_run_seconds", "Seconds since the last completed retention pass",
		func() int64 { return int64(retentionWorker.SinceLastRun().Seconds()) }); err != nil {
		slog.Error("failed to register retention metrics", "error", err)
	}
	if err := metrics.ObserveGauge("retention_removed_total", "Records deleted by retention since start",
		func() int64 { return retentionWorker.Stats().Removed }); err != nil {
		slog.Error("failed to register retention metrics", "error", err)
	}
	// Non-zero and rising means a store is refusing to be pruned, which ends
	// as a full disk however correct the policy is.
	if err := metrics.ObserveGauge("retention_failures_total", "Retention passes that failed on a store",
		func() int64 { return retentionWorker.Stats().Failures }); err != nil {
		slog.Error("failed to register retention metrics", "error", err)
	}

	// A worker that had to be restarted is a worker that stopped, and until it
	// came back nothing it was responsible for was happening. The process stays
	// up and both health endpoints stay green throughout, so this number is the
	// only thing that distinguishes a gateway sending mail from one that has
	// been failing to for the last ten minutes. Any non-zero value deserves a
	// look; a rising one is an outage.
	if err := metrics.ObserveGauge("worker_restarts_total", "Background workers restarted after a panic",
		workerRestarts.Load); err != nil {
		slog.Error("failed to register worker metrics", "error", err)
	}

	// Goroutines, heap and the connection pool. Everything above measures the
	// work; this measures whether the process doing it is growing, which is
	// what decides whether it survives a month rather than an afternoon.
	// The method, not its result: on a fresh install setup has not installed
	// a database yet, and the pool gauges have to follow the one it installs.
	if err := metrics.ObserveProcess(conn.GetDB); err != nil {
		slog.Error("failed to register process metrics", "error", err)
	}

	// Its own listener rather than a route on the API. Keeping it off the
	// public surface is the point, and a separate server also means a metrics
	// scrape cannot be starved by the API's own timeouts.
	var metricsServer *http.Server
	if *metricsAddrFlag != "" {
		metricsMux := http.NewServeMux()
		metricsMux.Handle("/metrics", metrics.Handler())

		// Backup lives here because this is the process that can actually do
		// it: the Pebble stores are held exclusively while the gateway runs,
		// so an external command cannot snapshot them without downtime.
		//
		// It is mounted only when nothing outside this machine can reach it.
		// The endpoint takes no credentials, on the reasoning that a loopback
		// caller is already an operator on the box — which is true, and stops
		// being true the moment anyone binds this listener elsewhere. That is
		// not a hypothetical misconfiguration: --metrics-addr exists precisely
		// so Prometheus can scrape from another host, and 0.0.0.0:9090 is the
		// obvious way to arrange it.
		//
		// What that combination gave up, demonstrated rather than guessed: an
		// unauthenticated POST from another address wrote the SQL database,
		// every Pebble store and config.yaml — which carries the auth signing
		// key, and the data key on installations that do not set
		// PANMAIL_SECRET_KEY — to a path chosen in the query string, and
		// returned a manifest itemising it.
		//
		// Metrics need to be scrapable remotely. This does not. So the two
		// part company when the listener is not loopback.
		if !isLoopbackAddr(*metricsAddrFlag) {
			slog.Warn("backup and profiling endpoints not mounted: the metrics listener is reachable from outside this machine",
				"addr", *metricsAddrFlag,
				"detail", "/admin/backup takes no credentials and writes the database, the stores and the auth signing key to a path the caller names; /debug/pprof dumps memory and can be made to burn CPU on request",
				"fix", "take backups with `panmail backup`, or run a second gateway with --metrics-addr on loopback")
		} else {
			mountBackupEndpoint(metricsMux, conn, cfg, keyring, eventRepo, inboundRepo, logStore)

			// The other half of the leak story. panmail_goroutines climbing
			// over a week says something is accumulating; it does not say
			// what, and without this the only way to find out is to rebuild
			// with profiling and wait for it to happen again — by which time
			// the process holding the evidence has been restarted.
			//
			// Same gate as the backup endpoint, and for a comparable reason: a
			// heap profile is a dump of whatever the process is holding, which
			// includes message bodies and decrypted credentials, and /profile
			// will spend thirty seconds of CPU for anyone who asks.
			mountProfiling(metricsMux)
		}

		metricsServer = &http.Server{
			Addr:              *metricsAddrFlag,
			Handler:           metricsMux,
			ReadHeaderTimeout: readHeaderTimeout,
		}
		go func() {
			slog.Info("metrics listener started", "addr", *metricsAddrFlag)
			if err := metricsServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				// Not fatal: losing visibility is bad, but refusing to send
				// mail because the metrics port is taken would be worse.
				slog.Error("metrics listener stopped", "error", err)
			}
		}()
	}

	membershipUsecase := authusecases.NewMembershipUsecase(membershipRepo, userRepo, tenantRepo)

	userUsecase := authusecases.NewUserUsecase(userRepo, membershipRepo)

	authUsecase := authusecases.NewAuthUsecase(userRepo, tenantRepo, membershipRepo, swappableTokenMaker)
	authService := authservices.NewAuthService(authUsecase, membershipUsecase, userUsecase)

	userService := authservices.NewUserService(userUsecase, membershipUsecase)

	apiKeyUsecase := authusecases.NewApiKeyUsecase(apiKeyRepo)
	apiKeyService := authservices.NewApiKeyService(apiKeyUsecase)

	tenantService := tenantservices.NewTenantService(tenantUsecase)

	authMiddleware := authmiddlewares.NewAuthMiddleware(swappableTokenMaker, apiKeyUsecase).
		WithMemberships(membershipUsecase)

	// SMTP submission, for applications that already speak SMTP. It is a
	// second door onto the same pipeline, not a second pipeline: everything
	// it accepts goes through the send usecase the RPC handler calls, so the
	// rate limit, backlog ceiling, suppression list and anti-spoofing checks
	// apply to it unchanged.
	//
	// There are two ways to configure it and only one is in force at a time.
	// Flags win. A deployment that passes --smtp-addr keeps the behaviour it
	// has always had, down to being fatal when the listener will not build, and
	// the dashboard renders read-only. Everything else runs the listener from
	// the stored configuration, where an administrator can turn it on.
	var (
		smtpServer     *emailsmtp.Server
		smtpSupervisor *smtpusecases.Supervisor
		smtpFlags      *smtpusecases.FlagListener
	)

	if *smtpAddrFlag != "" {
		smtpServer, err = buildSMTPServer(
			*smtpAddrFlag, *smtpTLSCertFlag, *smtpTLSKeyFlag, *smtpAllowInsecureFlag,
			apiKeyUsecase, sendEmailUsecase,
		)
		if err != nil {
			// Fatal, unlike the metrics listener. An operator who asked for SMTP
			// and silently did not get it would find out from the application
			// that could not send.
			slog.Error("failed to configure the SMTP submission listener", "error", err)
			os.Exit(1)
		}
		go func() {
			slog.Info("SMTP submission listener started", "addr", smtpServer.Addr())
			if err := smtpServer.ListenAndServe(); err != nil && !errors.Is(err, net.ErrClosed) {
				slog.Error("SMTP submission listener stopped", "error", err)
			}
		}()
		smtpFlags = describeSMTPFlags(*smtpAddrFlag, *smtpTLSCertFlag, *smtpTLSKeyFlag, *smtpAllowInsecureFlag)
	} else {
		smtpSupervisor = smtpusecases.NewSupervisor(apiKeyUsecase, sendEmailUsecase, slog.Default())
	}

	// keyring != nil is what decides whether a certificate can be stored at
	// all: the private key is sealed with the data key and there is no
	// plaintext fallback, so the panel says so up front rather than failing at
	// save time.
	smtpSubmissionStore := smtpsubmissionstores.NewStore(conn, keyring)
	smtpSubmissionUsecase := smtpusecases.NewUsecase(
		smtpSubmissionStore,
		smtpSupervisor,
		smtpFlags,
		keyring != nil,
		*smtpReconcileIntervalFlag,
		slog.Default(),
	)

	if smtpSupervisor != nil {
		// Not fatal, and this is the one place the stored path deliberately
		// differs from the flag path. A flag that will not bind is a mistake in
		// a deployment nobody can fix without a restart anyway. A stored row is
		// fixable from the dashboard, and exiting here would take down the
		// dashboard that is the only way to fix it.
		if err := smtpSubmissionUsecase.Reconcile(workerCtx); err != nil {
			slog.Error("the stored SMTP submission configuration could not be applied",
				"error", err,
				"fix", "correct it under Settings, or start with --smtp-addr to configure the listener by flag")
		}
		runWorker(&workers, workerCtx, "smtp-submission", func() { smtpSubmissionUsecase.Run(workerCtx) })
	}

	settingsService := settingsservices.NewSettingsService(settingsUsecase, smtpSubmissionUsecase,
		// Every store that seals a value, or its rows are left on the old key.
		settingsusecases.NewDataKeyUsecase(keyring,
			providerRepo.(settingsusecases.SecretRotator),
			webhookRepo.(settingsusecases.SecretRotator),
			sentCopyRepo.(settingsusecases.SecretRotator),
			pushRepo.(settingsusecases.SecretRotator),
			whatsappRepo.(settingsusecases.SecretRotator),
			telegramRepo.(settingsusecases.SecretRotator),
			smtpSubmissionStore.(settingsusecases.SecretRotator),
		))

	setupUsecase := setupusecases.NewSetupUsecase(authUsecase, conn, swappableTokenMaker, trackingSigner, setupDataKey, migrate)
	setupService := setupservices.NewSetupService(setupUsecase)
	warnIfSetupIsStillOpen(setupUsecase)

	// 5. Setup Health Check
	healthChecker := grpchealth.NewStaticChecker()

	// 6. Setup ConnectRPC Transport
	rbacInterceptor := authmiddlewares.NewRBACInterceptor()
	interceptors := connect.WithOptions(
		connect.WithInterceptors(rbacInterceptor),

		// connect documents zero — the default, and what this was — as
		// allowing any message size. Every RPC would read whatever it was
		// given into memory before a handler saw it, and SignIn and the setup
		// calls are unauthenticated by design, so that needed no credentials.
		//
		// The compressed case is worse than the raw one: without a limit,
		// decompression is unbounded too, and a few megabytes of gzip expand
		// into as much memory as the attacker cares to name.
		connect.WithReadMaxBytes(maxRPCRequestBytes),
	)

	mux := http.NewServeMux()

	// Every RPC handler is mounted through this one helper, which always
	// applies the interceptor chain. Registering a service without
	// authorization is therefore not something that can be done by
	// forgetting an argument.
	rpc := &rpcRegistrar{mux: mux, interceptors: interceptors}
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return providerconnect.NewHandler(emailProviderService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) { return emailconnect.NewHandler(emailService, o) })
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewAuthServiceHandler(authService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewApiKeyServiceHandler(apiKeyService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewUserServiceHandler(userService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewTenantServiceHandler(tenantService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewSetupServiceHandler(setupService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewTemplateServiceHandler(templateService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewSuppressionServiceHandler(suppressionService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewEmailFilterServiceHandler(emailFilterService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewWebhookServiceHandler(webhookService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewSystemSettingsServiceHandler(settingsService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewSystemServiceHandler(updateservices.New(updateChecker), o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewEventServiceHandler(eventService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewInboundServiceHandler(inboundService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewLogServiceHandler(logService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewSentCopyServiceHandler(sentCopyService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewPushServiceHandler(pushService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewWhatsAppServiceHandler(whatsappService, o)
	})
	rpc.register(func(o connect.Option) (string, http.Handler) {
		return panmailv1connect.NewTelegramServiceHandler(telegramService, o)
	})
	mux.Handle(grpchealth.NewHandler(healthChecker))

	// Liveness: is this process still working? The answer being no means
	// restart it, so this deliberately checks nothing external — a database
	// outage must not be answered by restarting every instance at once.
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		res, err := healthChecker.Check(r.Context(), &grpchealth.CheckRequest{Service: ""})
		if err != nil || res.Status != grpchealth.StatusServing {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte("Service Unavailable"))
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	})

	// Readiness: can this instance serve a request right now? The answer being
	// no means stop sending it traffic. Until this existed, /healthz was the
	// only endpoint and it reported the process, so an instance whose database
	// was unreachable stayed in the load balancer and failed every request it
	// was given.
	readiness := health.New()
	// The connection, not the handle: setup installs a database after
	// startup, and a probe holding the handle it was given would report
	// the old one forever.
	readiness.Register("database", health.SQL(conn))
	mux.HandleFunc("/readyz", readiness.ReadyHandler())
	mux.Handle("/webhooks/", webhookHandler)
	mux.Handle("/inbound/", inboundWebhookHandler)
	mux.Handle(whatsappusecases.WebhookPath, whatsappWebhookHandler)
	mux.Handle(telegramusecases.WebhookPath, telegramWebhookHandler)
	mux.HandleFunc("/track/open/", trackingHandler.HandleOpen)
	mux.HandleFunc("/track/click/", trackingHandler.HandleClick)
	mux.Handle("/unsubscribe/", unsubscribeHandler)

	// 6. Serve Frontend (Embedded or Disk)
	serveUI := *builtUIFlag || web.IsBuiltUI
	if serveUI {
		var uiFS fs.FS
		if web.IsBuiltUI {
			slog.Info("serving embedded UI")
			var err error
			uiFS, err = fs.Sub(web.Dist, "dist")
			if err != nil {
				slog.Error("failed to create sub fs for dist", "error", err)
			}
		} else {
			slog.Info("serving UI from filesystem (web/dist)")
			uiFS = os.DirFS("web/dist")
		}

		if uiFS != nil {
			mux.Handle("/", webui.New(uiFS, webui.Options{
				Immutable: web.IsBuiltUI,
				IsSetup:   setupUsecase.IsSetup,
			}))
		}
	} else {
		slog.Info("UI not embedded in this build and --built-ui flag not provided")
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = defaultPort
	}

	// Every request is served under this context, so cancelling it at shutdown
	// is what ends a stream that would otherwise hold the drain open.
	requestCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()

	srv := &http.Server{
		Addr:    ":" + port,
		Handler: h2c.NewHandler(authMiddleware.Handle(mux), &http2.Server{}),
		BaseContext: func(net.Listener) context.Context {
			return requestCtx
		},

		// Without these a client can hold a connection open indefinitely by
		// dribbling out a request, and enough of those exhaust the server.
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	// 7. Graceful Shutdown
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	go func() {
		slog.Info("Starting Email Gateway API", "port", port)
		healthChecker.SetStatus("", grpchealth.StatusServing)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("failed to start server", "error", err)
			os.Exit(1)
		}
	}()

	<-stop
	slog.Info("Shutting down server...")

	// Stop accepting requests, let the workers finish what they already
	// claimed, and only then close the stores. Closing Pebble while a worker is
	// still writing to it is a crash, and dropping an in-flight send loses mail
	// the caller was told had been accepted. See shutdown.go for the budget.
	listeners := []func(context.Context) error{srv.Shutdown}
	if metricsServer != nil {
		listeners = append(listeners, metricsServer.Shutdown)
	}
	// Draining matters more here than for a scrape endpoint: a client mid-DATA
	// has already been told to send, and dropping the connection makes it retry
	// a message that may yet be queued. Exactly one of these is ever running.
	if smtpServer != nil {
		listeners = append(listeners, smtpServer.Shutdown)
	}
	if smtpSupervisor != nil {
		listeners = append(listeners, func(ctx context.Context) error {
			smtpSupervisor.Close(ctx)
			return nil
		})
	}
	shutdownPlan{
		budget:       shutdownBudget,
		preStopDelay: *shutdownDelayFlag,
		requestGrace: requestDrainGrace,
		withdraw: func() {
			readiness.Drain()
			healthChecker.SetStatus("", grpchealth.StatusNotServing)
		},
		listeners:      listeners,
		cancelRequests: cancelRequests,
		stopWorkers:    stopWorkers,
		waitWorkers:    func(d time.Duration) bool { return waitForWorkers(&workers, d) },
		closeProviders: providerFactory.Close,
	}.run()

	slog.Info("Server stopped gracefully")
}

// mountBackupEndpoint serves a backup of the running gateway.
//
// Mounted only on a loopback listener: it takes no credentials, and what it
// writes — the database, every store, and the config file carrying the auth
// signing key — goes to a directory the caller names. See the call site.
func mountBackupEndpoint(
	mux *http.ServeMux,
	conn db.Connection,
	cfg *config.Config,
	keyring *secrets.Keyring,
	eventRepo, inboundRepo, logStore any,
) {
	mux.HandleFunc("/admin/backup", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		out := r.URL.Query().Get("out")
		if out == "" {
			http.Error(w, "out= is required", http.StatusBadRequest)
			return
		}

		// The configuration as it is now, not as it was at boot. On a fresh
		// install there was none at boot and setup wrote it later; reading the
		// boot-time value dereferenced nil and the endpoint panicked on every
		// request until the process was restarted.
		current := cfg
		if current == nil {
			loaded, err := config.Load()
			if err != nil {
				slog.Error("backup could not read the configuration", "error", err)
				http.Error(w, "could not read the configuration: "+err.Error(), http.StatusInternalServerError)
				return
			}
			current = loaded
		}
		sqlDB := conn.GetDB()
		if current == nil || sqlDB == nil {
			http.Error(w, "not configured yet: complete setup first, there is nothing to back up", http.StatusServiceUnavailable)
			return
		}

		opts := backup.Options{
			OutDir:     out,
			SQLDB:      sqlDB,
			SQLEngine:  current.Database.Type,
			SQLitePath: current.Database.FilePath,
			Version:    Version,
			Stores:     map[string]backup.Checkpointer{},
			Dirs:       map[string]string{"archives": eventstores.ArchiveDir()},
		}
		if path, err := config.GetConfigPath(); err == nil {
			opts.ConfigPath = path
		}
		opts.SecretKeyID = keyring.PrimaryKeyID()

		// Every store, or none. A backup missing one of them restores into
		// a gateway that has lost its events or its inbound mail, which is
		// worse than a backup that refused to be taken.
		for name, store := range map[string]any{
			"events.db":  eventRepo,
			"inbound.db": inboundRepo,
			"logs.db":    logStore,
		} {
			cp, ok := store.(backup.Checkpointer)
			if !ok {
				http.Error(w, fmt.Sprintf("%s cannot snapshot itself", name), http.StatusInternalServerError)
				return
			}
			opts.Stores[name] = cp
		}

		manifest, err := backup.Run(r.Context(), opts)
		if err != nil {
			slog.Error("backup failed", "error", err)
			// The full error, deliberately, unlike every public handler: this
			// is mounted only on a loopback listener, the caller is an operator
			// asking why their backup did not happen, and "internal error"
			// would send them to the log for something they asked for directly.
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		slog.Info("backup written", "out", out, "contents", manifest.Stores)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(manifest)
	})
}

// discardDefaultMux throws away the routes net/http/pprof registers on import.
//
// Importing that package by name rather than as `_` does not avoid this, which
// is the trap: Go runs a package's init whichever form the import takes, and
// pprof's init wires five handlers into http.DefaultServeMux. The `_` form only
// satisfies the unused-import rule. So merely depending on pprof puts profiling
// on the default mux, and it stays there whether or not anything is meant to
// serve it.
//
// Nothing here serves DefaultServeMux today. That is a fact about the current
// code rather than a property of it, and the cost of it changing — a heap dump
// of message bodies and decrypted credentials on the public listener — is too
// high to leave resting on nobody ever writing http.ListenAndServe(addr, nil).
// Emptying it makes the guarantee structural, and mountProfiling then puts the
// handlers exactly where the loopback gate can see them.
func discardDefaultMux() {
	http.DefaultServeMux = http.NewServeMux()
}

// mountProfiling serves the standard Go profiles on the mux it is given.
func mountProfiling(mux *http.ServeMux) {
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
}

// isLoopbackAddr reports whether a listen address is reachable only from this
// machine. An empty or wildcard host is not: ":9090" and "0.0.0.0:9090" both
// bind every interface.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// warnIfUnsubscribeLinksWillNotWork checks the one setting that silently costs
// bulk deliverability.
//
// RFC 8058 requires the one-click endpoint to be HTTPS, and gsmail refuses to
// build the header pair otherwise, so an http base_url means every message goes
// out without List-Unsubscribe. Gmail and Yahoo have required that pair from
// bulk senders since February 2024 and measure compliance across a sending
// domain, so this does not degrade one campaign — it degrades everything sent
// from that domain.
//
// It is an easy setting to get wrong in exactly the deployment this ships for.
// Behind a TLS-terminating proxy the gateway's own address is http, and
// configuring that here is the natural mistake; base_url has to be the public
// URL a recipient's mail client will open, not the one the proxy dials.
//
// Said once, at startup. The send path already warns, but it warns per message
// — a load run produced ten thousand identical lines, which is not a signal,
// it is what buries one.
// unsubscribeLinksBroken reports whether this base URL yields no one-click
// header. Separate from the warning so the rule can be tested directly.
func unsubscribeLinksBroken(baseURL string) bool {
	if baseURL == "" {
		return true
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return true
	}
	return !strings.EqualFold(u.Scheme, "https")
}

func warnIfUnsubscribeLinksWillNotWork(baseURL string) {
	if !unsubscribeLinksBroken(baseURL) {
		return
	}

	reason := "is not https"
	switch {
	case baseURL == "":
		reason = "is not configured"
	case !strings.Contains(baseURL, "://"):
		reason = "has no scheme"
	}

	slog.Warn("messages will be sent without one-click unsubscribe: app.base_url "+reason,
		"base_url", baseURL,
		"detail", "RFC 8058 requires an https endpoint, so the List-Unsubscribe pair is omitted entirely. "+
			"Gmail and Yahoo have required it from bulk senders since February 2024 and judge a whole sending domain by it.",
		"fix", "set app.base_url to the public https URL a recipient's mail client will open, "+
			"not the address a TLS-terminating proxy dials")
}

// warnIfSetupIsStillOpen names the window between deploying and configuring.
//
// Setup has to be reachable without credentials — there is no account to
// authenticate against until it has run — so the only thing standing between a
// stranger and this instance is that nobody has configured it yet. Whoever
// completes setup chooses the admin account and the database, which is to say
// they own it. TestDatabaseConnection is open for the same reason and until the
// same moment, and it will dial any host and port it is given, so it also
// answers "does this internal address run PostgreSQL" for anyone who asks.
//
// Both close permanently the moment setup completes. The exposure is real
// because that moment is whenever an operator gets round to it, and a container
// that came up an hour ago behind a public ingress has been open the whole time.
//
// This cannot be fixed by a log line — the fix is a setup token, which is a
// change to first-run for everyone. Saying it plainly at least means the
// operator knows the clock is running.
// setupIsStillOpen reports whether anyone reaching this instance could complete
// setup. Separate from the warning so the rule can be tested.
func setupIsStillOpen(u setupusecases.SetupUsecase) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	isSetup, err := u.IsSetup(ctx)
	if err != nil {
		// Not knowing is not the same as being open, and a database that is
		// not reachable yet is reported by readiness.
		return false
	}
	return !isSetup
}

func warnIfSetupIsStillOpen(u setupusecases.SetupUsecase) {
	if !setupIsStillOpen(u) {
		return
	}

	slog.Warn("this instance is not set up, and setup needs no credentials",
		"detail", "anyone who can reach this gateway can complete setup, which chooses the "+
			"administrator account and the database. Until then TestDatabaseConnection will also "+
			"dial any host and port it is given.",
		"fix", "complete setup before exposing this instance, or keep it behind an allowlist until you have")
}

// rpcRegistrar mounts ConnectRPC handlers with a fixed interceptor chain.
type rpcRegistrar struct {
	mux          *http.ServeMux
	interceptors connect.Option
}

func (r *rpcRegistrar) register(build func(connect.Option) (string, http.Handler)) {
	pattern, handler := build(r.interceptors)
	r.mux.Handle(pattern, handler)
}

// workerRestarts counts how many times a worker had to be brought back, so a
// process that is quietly limping is visible as something other than healthy.
var workerRestarts atomic.Int64

// runWorker starts a background worker and keeps it running.
//
// Recovering the panic is not enough on its own, which is what this used to do:
// it logged and let the goroutine end, and a worker that has ended is
// indistinguishable from one with nothing to do. The gateway stays up, /healthz
// and /readyz both stay green because the process and the database are fine,
// and mail simply stops. The queue worker already recovers per message, so
// reaching here means the panic was in the loop itself — claiming, pruning,
// reading a tenant's retry pattern — and none of those get better by being left
// alone.
//
// So it restarts, with a backoff, until the context says to stop. A worker
// panicking in a tight loop then costs one log line per second rather than a
// spin, and the restart count is published for anything watching.
func runWorker(wg *sync.WaitGroup, ctx context.Context, name string, fn func()) {
	wg.Add(1)
	go func() {
		defer wg.Done()

		delay := workerRestartDelay
		for {
			if ctx.Err() != nil {
				return
			}

			if panicked := runOnce(name, fn); !panicked {
				// A clean return means the worker finished on purpose, which
				// for all of these means the context was cancelled.
				return
			}

			workerRestarts.Add(1)
			slog.Warn("restarting a worker that panicked", "worker", name, "in", delay)

			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			if delay < workerRestartMaxDelay {
				delay *= 2
			}
		}
	}()
}

// runOnce runs a worker to completion, reporting whether it panicked.
func runOnce(name string, fn func()) (panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			// With the stack, because the log line is the only artefact left:
			// "background worker panicked" names the worker and nothing about
			// where, which is the wrong half of the information.
			slog.Error("background worker panicked",
				"worker", name, "panic", r, "stack", string(debug.Stack()))
			panicked = true
		}
	}()
	fn()
	return false
}

// waitForWorkers reports whether every worker finished within the timeout.
func waitForWorkers(wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// newTrackingSigner derives the key that signs open and click links. It is
// bound to the instance's signing key so that links survive restarts.
//
// Before setup there is no symmetric key to derive from, so the signer is left
// without one and refuses to sign. It used to fall back to a fixed placeholder
// key, on the reasoning that no links are generated before setup anyway. That
// held, but it was the wrong window: the signer is built once here, and setup
// generates the real key later in the same process, so everything sent between
// setup and the next restart was signed with the placeholder. The restart then
// derived the real key and rejected every one of those links, which were by
// then delivered and unfixable. Setup now swaps the key in as soon as it has
// one, and an unkeyed signer suppresses tracking rather than minting links that
// cannot outlive the process.
func newTrackingSigner(cfg *config.Config) (*tracking.Signer, error) {
	if cfg == nil || cfg.Auth.SymmetricKey == "" {
		return tracking.NewSigner(nil), nil
	}

	return tracking.NewSigner(tracking.DeriveKey(cfg.Auth.SymmetricKey)), nil
}

func buildUI(version string) {
	fmt.Printf("🚀 Building UI (version: %s)...\n", version)

	// Check if bun is installed
	if _, err := exec.LookPath("bun"); err != nil {
		fmt.Println("❌ Error: 'bun' is not installed. Please install bun to build the UI.")
		os.Exit(1)
	}

	cmd := exec.Command("bun", "install")
	cmd.Dir = "web"
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Printf("❌ Failed to run bun install: %v\n", err)
		os.Exit(1)
	}

	cmd = exec.Command("bun", "run", "build")
	cmd.Dir = "web"
	cmd.Env = append(os.Environ(), fmt.Sprintf("VITE_APP_VERSION=%s", version))
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Printf("❌ Failed to build UI: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("✅ UI built successfully.")
}

// gitVersion is the release tag the working tree is on, without the leading
// "v", the same value the Makefile derives and goreleaser passes: "2.2.2" on the
// tag, "2.2.2-3-gabc1234" past it. Outside a git checkout, or in one that has
// no tags (a shallow clone), it is "development": never a bare commit hash,
// which reads like a version and is not one.
func gitVersion() string {
	out, err := exec.Command("git", "describe", "--tags", "--dirty").Output()
	if v := strings.TrimPrefix(strings.TrimSpace(string(out)), "v"); err == nil && v != "" {
		return v
	}
	return "development"
}

func handleBuildCommand() {
	buildFlags := flag.NewFlagSet("build", flag.ExitOnError)
	builtUI := buildFlags.Bool("built-ui", false, "Build and embed the UI")
	version := buildFlags.String("version", "", "Version to build (default: the git tag this checkout is on, else development)")

	_ = buildFlags.Parse(os.Args[2:])
	if *version == "" {
		*version = gitVersion()
	}

	// Check if we are in the project root by checking for go.mod
	if _, err := os.Stat("go.mod"); os.IsNotExist(err) {
		fmt.Println("❌ Error: build command must be run from the project root.")
		os.Exit(1)
	}

	if *builtUI {
		buildUI(*version)
	}

	fmt.Println("🚀 Building Panmail backend...")

	// ldflags needs to be a single string for the -ldflags flag
	ldflags := fmt.Sprintf("-s -w -X main.Version=%s", *version)
	args := []string{"build"}
	if *builtUI {
		args = append(args, "-tags", "builtui")
	}
	args = append(args, "-ldflags", ldflags, "-o", "panmail", "./cmd/api")

	cmd := exec.Command("go", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Printf("❌ Failed to build backend: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("✅ Panmail built successfully.")
}

func migrate(conn db.Connection, dbType string) error {
	return migrator.Run(conn.GetDB(), dbType)
}

// handleRotateSecretsCommand rewrites every stored credential under the
// current primary key.
//
// The rotation itself is three steps for an operator, and only the middle one
// is this command:
//
//  1. Generate a key, set it as PANMAIL_SECRET_KEY, and move the old one into
//     PANMAIL_SECRET_KEYS_RETIRED. Restart. New writes use the new key; old
//     values still read.
//  2. Run this. Every value is rewritten under the new key.
//  3. Remove PANMAIL_SECRET_KEYS_RETIRED and restart. The old key is now
//     genuinely unused.
//
// Running it before step 1 is harmless: nothing needs rotating and it reports
// zero. Running it twice is harmless for the same reason.
func handleRotateSecretsCommand() {
	fs := flag.NewFlagSet("rotate-secrets", flag.ExitOnError)
	configFlag := fs.String("config", "", "Path to configuration file")
	_ = fs.Parse(os.Args[2:])

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	if *configFlag != "" {
		config.SetConfigPath(*configFlag)
	}

	cfg, err := config.Load()
	if err != nil || cfg == nil {
		fmt.Fprintf(os.Stderr, "cannot rotate secrets: no configuration found (%v)\n", err)
		os.Exit(1)
	}

	// Resolve, never generate. EnsureDataKey invents a key when it finds none
	// and writes it to the config, which is right at first start and exactly
	// wrong here: a rotation is the one operation where an existing key is
	// mandatory, and inventing one turns "I cannot read your data" into "I
	// have silently replaced your key" — leaving every stored credential
	// unreadable with no indication of which key was lost.
	dataKey, err := config.ResolveDataKey(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr,
			"cannot rotate secrets: no encryption key is configured. Set %s to the key currently in use.\n",
			secrets.EnvKeyName)
		os.Exit(1)
	}

	retired := config.RetiredDataKeys(cfg)
	keyring, err := secrets.NewKeyring(dataKey, retired...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot build the keyring: %v\n", err)
		os.Exit(1)
	}

	sqlDB, err := db.Connect(cfg.Database)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot connect to the database: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = db.Close(sqlDB) }()

	conn := db.NewConnection(sqlDB)

	// Every store that holds an encrypted value, not just the providers.
	//
	// Missing one is the failure that only appears after the old key is
	// dropped: those rows can no longer be decrypted, and whatever depends on
	// them stops working with no obvious cause. Webhook signing secrets were
	// exactly that gap.
	type rotator interface {
		RotateSecrets(ctx context.Context) (int, error)
	}
	stores := []struct {
		name string
		repo any
	}{
		{"provider", postgres.NewStore(conn, keyring)},
		{"webhook", webhookstores.NewStore(conn, keyring)},
		{"Sent copies", sentcopystores.NewStore(conn, keyring)},
		{"push provider", pushstores.NewStore(conn, keyring)},
		{"WhatsApp provider", whatsappstores.NewStore(conn, keyring)},
		{"Telegram bot", telegramstores.NewStore(conn, keyring)},
		{"SMTP submission", smtpsubmissionstores.NewStore(conn, keyring)},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	total := 0
	for _, s := range stores {
		r, ok := s.repo.(rotator)
		if !ok {
			fmt.Fprintf(os.Stderr, "this build cannot rotate %s secrets\n", s.name)
			os.Exit(1)
		}
		rotated, err := r.RotateSecrets(ctx)
		total += rotated
		if err != nil {
			// Partial progress is reported rather than hidden: the pass is
			// idempotent, so the operator can fix the cause and run it again.
			fmt.Fprintf(os.Stderr, "rotation stopped in %s secrets after %d row(s): %v\n", s.name, rotated, err)
			os.Exit(1)
		}
		if rotated > 0 {
			fmt.Printf("rotated %d %s secret(s)\n", rotated, s.name)
		}
	}

	fmt.Printf("rotated %d row(s) onto key %s\n", total, keyring.PrimaryKeyID())
	if total == 0 {
		fmt.Println("nothing needed rotating; every stored secret is already on the current key")
	}
	if len(retired) > 0 {
		fmt.Printf("you can now remove %s and restart\n", secrets.EnvRetiredKeysName)
	}
}

// handleBackupCommand writes a consistent snapshot of everything a gateway
// would need to be rebuilt.
//
// Run against a live installation. Both store engines can snapshot themselves
// while being written to, which is the reason this exists rather than a line in
// a runbook telling someone to copy directories: a filesystem copy of an open
// Pebble store or a SQLite file in WAL mode opens cleanly and is quietly
// missing writes.
func handleBackupCommand() {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	configFlag := fs.String("config", "", "Path to configuration file")
	outFlag := fs.String("out", "", "Directory to write the backup into (required)")
	logDirFlag := fs.String("log-dir", "logs.db", "Directory for logs database")
	eventDirFlag := fs.String("event-dir", "events.db", "Directory for events database")
	inboundDirFlag := fs.String("inbound-dir", "inbound.db", "Directory for inbound database")
	_ = fs.Parse(os.Args[2:])

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn})))

	if *outFlag == "" {
		fmt.Fprintln(os.Stderr, "backup: --out is required")
		os.Exit(1)
	}
	if *configFlag != "" {
		config.SetConfigPath(*configFlag)
	}

	cfg, err := config.Load()
	if err != nil || cfg == nil {
		fmt.Fprintf(os.Stderr, "backup: no configuration found (%v)\n", err)
		os.Exit(1)
	}

	sqlDB, err := db.Connect(cfg.Database)
	if err != nil {
		fmt.Fprintf(os.Stderr, "backup: cannot connect to the database: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = db.Close(sqlDB) }()

	opts := backup.Options{
		OutDir:     *outFlag,
		SQLDB:      sqlDB,
		SQLEngine:  cfg.Database.Type,
		SQLitePath: cfg.Database.FilePath,
		Version:    Version,
		Stores:     map[string]backup.Checkpointer{},
		Dirs:       map[string]string{"archives": eventstores.ArchiveDir()},
	}

	if path, err := config.GetConfigPath(); err == nil {
		opts.ConfigPath = path
	}

	// Recorded rather than included: a restore that lands on the wrong key
	// produces unreadable credentials and an error nobody can place, and the
	// fingerprint turns that into a sentence.
	if key, err := config.ResolveDataKey(cfg); err == nil {
		if keyring, err := secrets.NewKeyring(key); err == nil {
			opts.SecretKeyID = keyring.PrimaryKeyID()
		}
	}

	// A running gateway holds these open exclusively, so this only works with
	// it stopped. Silently skipping a store that cannot be opened is how a
	// backup comes to report success while containing a quarter of the data —
	// the failure that this whole command exists to prevent.
	type pebbleStore struct {
		name string
		open func() (interface{ Close() error }, error)
	}
	for _, st := range []pebbleStore{
		{"events.db", func() (interface{ Close() error }, error) { return eventstores.NewStore(*eventDirFlag) }},
		{"inbound.db", func() (interface{ Close() error }, error) { return inboundstores.NewStore(*inboundDirFlag) }},
		{"logs.db", func() (interface{ Close() error }, error) { return logging.NewPebbleStore(*logDirFlag) }},
	} {
		store, err := st.open()
		if err != nil {
			fmt.Fprintf(os.Stderr,
				"backup: cannot open %s: %v\n\n"+
					"These stores are held exclusively by a running gateway. Either stop it and\n"+
					"run this again, or take the backup from the gateway itself:\n"+
					"  curl -X POST 'http://127.0.0.1:9090/admin/backup?out=%s'\n",
				st.name, err, *outFlag)
			os.Exit(1)
		}
		if cp, ok := store.(backup.Checkpointer); ok {
			opts.Stores[st.name] = cp
		} else {
			fmt.Fprintf(os.Stderr, "backup: %s cannot snapshot itself\n", st.name)
			os.Exit(1)
		}
		defer store.Close()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	manifest, err := backup.Run(ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "backup failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("backup written to %s\n", *outFlag)
	fmt.Printf("  contents: %s\n", strings.Join(manifest.Stores, ", "))
	for _, note := range manifest.Notes {
		fmt.Printf("  note: %s\n", note)
	}
}

// buildSMTPServer constructs the SMTP submission listener, or returns nil when
// the operator did not ask for one.
//
// The insecure-auth decision is made here rather than left to the transport so
// the reasoning is visible next to the other listen-address guards: an API key
// travels as the SMTP password, and on a listener reachable from another host
// that is a credential in plaintext on the wire.
func buildSMTPServer(
	addr, certFile, keyFile string,
	allowInsecure bool,
	verifier emailsmtp.APIKeyVerifier,
	sender emailsmtp.Sender,
) (*emailsmtp.Server, error) {
	if addr == "" {
		return nil, nil
	}

	cfg := emailsmtp.Config{
		Addr:              addr,
		AllowInsecureAuth: allowInsecure,
	}

	switch {
	case certFile != "" && keyFile != "":
		certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("load SMTP TLS keypair: %w", err)
		}
		cfg.TLSConfig = &tls.Config{
			Certificates: []tls.Certificate{certificate},
			MinVersion:   tls.VersionTLS12,
		}
	case certFile != "" || keyFile != "":
		return nil, errors.New("both --smtp-tls-cert and --smtp-tls-key are required to enable STARTTLS")
	}

	if cfg.TLSConfig == nil && allowInsecure && !isLoopbackAddr(addr) {
		// Not refused: a private container network is a legitimate place to
		// run this, and the gateway cannot tell one from the open internet by
		// looking at a bind address. Said plainly and once, so the choice is
		// on the record rather than a surprise in a packet capture.
		slog.Warn("SMTP AUTH is accepted without TLS on a listener reachable from other hosts",
			"addr", addr,
			"detail", "an API key is sent as the SMTP password and carries the tenant's full sending authority",
			"fix", "pass --smtp-tls-cert and --smtp-tls-key, or bind --smtp-addr to loopback")
	}

	return emailsmtp.NewServer(cfg, verifier, sender, slog.Default())
}

// describeSMTPFlags reports the flag-configured listener, so the dashboard can
// show an integrator real connection details.
//
// It describes the flags rather than the running server on purpose: the two
// cannot disagree, because a flag-configured listener that failed to build is
// fatal at startup, and nothing can change either of them afterwards. That is
// what separates this path from the stored one, which needs a last_error field
// precisely because a runtime change can fail without stopping the process.
func describeSMTPFlags(addr, certFile, keyFile string, allowInsecure bool) *smtpusecases.FlagListener {
	starttls := certFile != "" && keyFile != ""
	listener := &smtpusecases.FlagListener{
		STARTTLS:            starttls,
		InsecureAuthAllowed: !starttls && allowInsecure,
	}

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		// An address the listener accepted but this cannot split is not worth
		// guessing at. Reporting the port as zero tells the dashboard it has
		// nothing to show, which is the truth.
		return listener
	}
	if parsed, convErr := strconv.Atoi(port); convErr == nil {
		listener.Port = parsed
	}

	// A wildcard bind names no host a client could dial. Reporting it would
	// send an integrator to 0.0.0.0; reporting nothing lets the dashboard say
	// it is falling back to the base URL, which is at least a host that
	// answers.
	if !isWildcardHost(host) {
		listener.Host = host
	}
	return listener
}

// isWildcardHost reports whether a bind host stands for every interface rather
// than for somewhere a client can connect to.
func isWildcardHost(host string) bool {
	if host == "" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsUnspecified()
}

// seedSettingsFromConfig copies the settings out of config.yaml into the
// database the first time a deployment starts on a build that keeps them
// there. Without it, upgrading would silently reset an administrator's base
// URL, retry pattern and every retention policy to the defaults.
//
// It never overwrites. Every instance runs this at startup, and on all but the
// first the row already exists — so the correct outcome is to do nothing, which
// is what the ON CONFLICT DO NOTHING in seed_settings.sql expresses. That also
// makes it safe during a rolling deploy, where old and new instances run at
// once and the old one is still writing the file.
//
// A failure is logged, not fatal. The settings page still works — it reads and
// writes the database directly — and the values it shows are the defaults,
// which an administrator can correct. Refusing to boot would turn a first-run
// hiccup into an outage.
func seedSettingsFromConfig(repo settingsrepos.SettingsRepository, cfg *config.Config) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	seeded, err := repo.Seed(ctx, settingsentities.FromConfig(cfg))
	if err != nil {
		slog.Warn("could not seed system settings from the config file", "error", err)
		return
	}
	if seeded {
		slog.Info("system settings moved from the config file into the database",
			"note", "the file is no longer read for these values; edit them on the settings page")
	}
}

// warnAboutUnboundedRetention names the classes currently set to keep forever.
//
// Read straight from the repository rather than through the provider: this runs
// during wiring, before the refresh loop has published anything, and reporting
// "everything is unbounded" because a snapshot was empty would be worse than
// saying nothing.
func warnAboutUnboundedRetention(repo settingsrepos.SettingsRepository) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stored, err := repo.Get(ctx)
	if err != nil {
		// Not worth failing a boot over, and the settings page shows the same
		// thing to anyone who looks.
		return
	}

	p := retention.Resolve(stored)
	forever := make([]string, 0, 9)
	for _, c := range []struct {
		field string
		days  int
	}{
		{"log_retention_days", p.EventDays},
		{"message_retention_days", p.MessageDays},
		{"outbox_retention_days", p.OutboxDays},
		{"webhook_retention_days", p.WebhookDays},
		{"app_log_retention_days", p.AppLogDays},
		{"inbound_retention_days", p.InboundDays},
		{"archive_retention_days", p.ArchiveDays},
		{"quarantine_retention_days", p.QuarantineDays},
		{"analytics_retention_days", p.AnalyticsDays},
	} {
		if c.days == 0 {
			forever = append(forever, c.field)
		}
	}
	if len(forever) == 0 {
		return
	}

	slog.Info("some data is kept forever by policy",
		"classes", strings.Join(forever, ","),
		"note", "zero means keep forever; watch panmail_store_bytes_* and set a retention on the settings page if this was not deliberate")
}
