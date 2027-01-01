package usecases

import (
	"context"
	"testing"

	evententities "github.com/gsoultan/panmail/internal/event/repositories/entities"
)

type oneEventRepo struct{ countingRepo }

func (*oneEventRepo) GetByID(context.Context, string, string) (*evententities.EmailEvent, error) {
	return &evententities.EmailEvent{ID: "ev-1", MessageID: "m-1"}, nil
}

// A stored email comes with its attachments, so a caller that leaves it out
// must not pay for reading it either.
func TestGetEventLeavesTheMessageOutWhenAsked(t *testing.T) {
	repo := &oneEventRepo{}
	repo.messages = map[string]*evententities.EmailMessage{"m-1": {ID: "m-1"}}
	u := &processEventUsecase{repo: repo}

	for _, omit := range []bool{true, false} {
		event, message, err := u.GetEvent(t.Context(), "t", "ev-1", omit)
		if err != nil || event.GetId() != "ev-1" {
			t.Fatalf("omit %v: event = %v, %v", omit, event, err)
		}
		wantReads := 1
		if omit {
			wantReads = 0
		}
		if (message == nil) != omit || repo.reads != wantReads {
			t.Errorf("omit %v: message = %v after %d reads", omit, message, repo.reads)
		}
	}
}
