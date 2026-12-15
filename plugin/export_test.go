package plugin

import "log/slog"

// Errors of the code Internal that a test has to tell from any other of that code.
var (
	ErrLineTooLong   = errLineTooLong
	ErrCutLine       = errCutLine
	ErrPluginGone    = errPluginGone
	ErrSessionClosed = errSessionClosed
)

// JSONLinesLoggingTo returns the JSON Lines transport with a log of the test's own, so
// that a test can read what the plugin's side writes about a failed request.
func JSONLinesLoggingTo(log *slog.Logger) Transport {
	return jsonLines{log: log}
}
