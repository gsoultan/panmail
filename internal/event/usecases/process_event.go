package usecases

import (
	"context"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/event/repositories/entities"
)

type ListFilter struct {
	PageSize       int
	PageToken      string
	Recipient      string
	EventType      panmailv1.EmailEventType
	StartTime      time.Time
	EndTime        time.Time
	MessageID      string
	LatestOnly     bool
	RecipientExact bool
	Subject        string
}

type ResourcePoint struct {
	Timestamp    time.Time
	CPUUsage     float64
	MemoryUsage  uint64
	SystemLoad15 float64
}

type PerformanceMetrics struct {
	SentPerSecond   float64
	PushPerSecond   float64
	CPUUsage        float64
	MemoryUsage     uint64
	UptimeSeconds   uint64
	Goroutines      uint32
	DiskUsage       uint64
	OpenFiles       uint32
	CPUCores        uint32
	TotalMemory     uint64
	SystemLoad15    float64
	ResourceHistory []ResourcePoint
}

type ProcessEventUsecase interface {
	RecordEvent(ctx context.Context, tenantID, providerID, messageID string, eventType panmailv1.EmailEventType, recipient string, subject string, errorMessage string, metadata map[string]any) error
	ListEvents(ctx context.Context, tenantID string, filter ListFilter) ([]*panmailv1.EmailEvent, string, error)
	GetEvent(ctx context.Context, tenantID string, id string, omitMessage bool) (*panmailv1.EmailEvent, *panmailv1.EmailMessage, error)
	ListByMessageID(ctx context.Context, tenantID string, messageID string) ([]*panmailv1.EmailEvent, error)
	GetMetrics(ctx context.Context, tenantID string, startTime, endTime time.Time) (map[string]int64, []*panmailv1.MetricInfo, error)
	GetTimeSeriesMetrics(ctx context.Context, tenantID string, startTime, endTime time.Time, granularity string) (map[string]map[string]int64, error)

	SaveMessage(ctx context.Context, message *panmailv1.EmailMessage) error

	GetPerformanceMetrics(ctx context.Context) (PerformanceMetrics, error)

	ListArchives(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]entities.ArchiveInfo, string, error)
	GetArchive(ctx context.Context, tenantID, id string) ([]byte, string, error)

	// SetRedactionSource installs where the body-redaction level is read from.
	// Called during wiring; without it the usecase masks at the default level
	// rather than showing everything.
	SetRedactionSource(src RedactionSource)

	// SetSuppressor installs where an address is suppressed when an event says
	// it is finished. Called during wiring; without it a bounce is recorded
	// but nothing stops the next send, which is the behaviour this replaced.
	SetSuppressor(s Suppressor)
}

// Lifecycle is the wiring-time side of the event usecase that its consumers
// have no business with, kept off ProcessEventUsecase so the test doubles that
// stand in for it do not have to grow these methods.
type Lifecycle interface {
	// AddDiskUsageSource counts another store in the disk usage the
	// performance page reports. The event and inbound stores the usecase is
	// built with are counted already.
	AddDiskUsageSource(src DiskUsageSource)

	// SetPushAttemptsSource gives the live rate the push channel's sends:
	// take returns how many happened since it was last called.
	SetPushAttemptsSource(take func() uint64)

	// Close stops the background performance tracker. Called on shutdown,
	// before the stores it samples into are closed.
	Close() error
}

var _ Lifecycle = (*processEventUsecase)(nil)

type WebhookTrigger interface {
	Enqueue(tenantID string, event panmailv1.WebhookTriggerEvent, payload any)
}
