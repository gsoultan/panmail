package responses

import (
	"context"
	"log/slog"
	"slices"

	"google.golang.org/protobuf/types/known/timestamppb"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
)

// ForDetails reads a send's responses for its details page. A page must not
// fail for want of them, so a failure is logged and answers none.
func ForDetails(ctx context.Context, r Reader, tenantID, messageID string) []Response {
	if r == nil {
		return nil
	}
	rs, err := r.List(ctx, tenantID, messageID)
	if err != nil {
		slog.Warn("responses: failed to read a send's provider responses", "message_id", messageID, "error", err)
		return nil
	}
	return rs
}

// Of are the responses to one part of a send, as the API gives them: the
// answer to the send first.
func Of(rs []Response, subject string) []*panmailv1.ProviderResponse {
	var out []*panmailv1.ProviderResponse
	for _, r := range rs {
		if r.Subject != subject {
			continue
		}
		out = append(out, &panmailv1.ProviderResponse{
			Kind: panmailv1.ProviderResponseKind(r.Kind), Source: r.Source, Via: r.Via,
			HttpStatus: int32(r.HTTPStatus), Body: r.Body, At: timestamppb.New(r.At),
		})
	}
	slices.SortFunc(out, func(a, b *panmailv1.ProviderResponse) int { return int(a.Kind) - int(b.Kind) })
	return out
}
