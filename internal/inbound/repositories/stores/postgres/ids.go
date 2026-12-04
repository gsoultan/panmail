package postgres

import (
	"github.com/google/uuid"
	"github.com/gsoultan/panmail/internal/storage/ids"
)

func parseReceiptOwner(tenantID, providerID string) ([16]byte, [16]byte, error) {
	tid, err := ids.Parse(tenantID)
	if err != nil {
		return tid, [16]byte{}, err
	}
	pid, err := ids.Parse(providerID)
	return tid, pid, err
}

func newClaimToken() [16]byte { return uuid.New() }

func tokenString(t [16]byte) string { return ids.String(t) }
