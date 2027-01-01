package main

import (
	"regexp"
	"strings"
)

var userFacingACPPrefixRe = regexp.MustCompile(`(?i)\bacp:\s*`)

// cleanUserFacingError removes the underlying protocol prefix so internal implementation details (acp:)
// are not exposed to users. Errors already written to SQLite / run_events by older versions are also
// cleaned uniformly here.
func cleanUserFacingError(message string) string {
	return strings.TrimSpace(userFacingACPPrefixRe.ReplaceAllString(message, ""))
}
