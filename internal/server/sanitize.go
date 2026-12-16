package server

import (
	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/gateway"
)

// SanitizeDiagnosticText delegates to the shared gateway sanitizer.
func SanitizeDiagnosticText(input string, rt *config.RuntimeSettings, extraSecrets ...string) string {
	return gateway.SanitizeDiagnosticText(input, rt, extraSecrets...)
}
