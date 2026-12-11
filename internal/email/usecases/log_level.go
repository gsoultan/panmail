package usecases

import (
	"context"
	"log/slog"
)

// debugLogging reports whether the default logger records Debug.
//
// The send path's progress lines -- a batch claimed, a recipient started, a
// provider tried -- are Debug, not Info. At Info they were five lines per
// recipient, each encoded to JSON and written to the log store as well as
// stdout: profiled end to end, 8% of the gateway's CPU and a fifth of every
// byte a send allocated, saying nothing the delivery events do not already
// record. What stays at Info is one line per accepted message and one per
// delivered recipient; failures stay at Warn and Error.
//
// Checked before the call rather than left to slog, because building a call's
// arguments boxes each one into an interface whether or not the line is kept.
func debugLogging(ctx context.Context) bool {
	return slog.Default().Enabled(ctx, slog.LevelDebug)
}
