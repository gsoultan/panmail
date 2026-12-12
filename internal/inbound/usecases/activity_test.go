package usecases

import (
	"testing"
)

// noticingEvents counts the activity it is told of.
type noticingEvents struct {
	recordingEvents
	noted map[string]int
}

func (n *noticingEvents) NoteActivity(tenantID string) { n.noted[tenantID]++ }

// A stored inbound message moves the tenant's dashboard, as a recorded event
// does; a message skipped as already seen does not.
func TestStoredInboundMailIsNotedForTheDashboard(t *testing.T) {
	events := &noticingEvents{recordingEvents: *newRecordingEvents(), noted: map[string]int{}}
	u := NewInboundUsecase(newFakeRepo(), events, &fakeWebhooks{})

	msg := inbound("m-1", "hello")
	if err := u.Process(t.Context(), msg, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Process(t.Context(), msg, nil); err != nil {
		t.Fatal(err)
	}
	if got := events.noted[dedupTenant]; got != 1 {
		t.Errorf("activity noted %d times; want once, for the one message stored", got)
	}
}
