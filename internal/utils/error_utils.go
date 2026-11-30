package utils

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

const maxAPIErrorLines = 20

var htmlLineBreak = regexp.MustCompile(`(?i)<br\s*/?>|</br>`)

func HTTPStatusCode(err error) (int, bool) {
	var coded interface{ HTTPStatusCode() int }
	if errors.As(err, &coded) {
		return coded.HTTPStatusCode(), true
	}
	return 0, false
}

func APIErrorMessage(err error) string {
	var withBody interface{ Body() []byte }
	if !errors.As(err, &withBody) {
		return ""
	}
	var body map[string]interface{}
	if json.Unmarshal(withBody.Body(), &body) != nil {
		return ""
	}
	for _, key := range []string{"message", "Error", "error", "payload"} {
		if text, ok := body[key].(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(htmlLineBreak.ReplaceAllString(text, "\n"))
		}
	}
	return ""
}

func truncateLines(text string, limit int) string {
	lines := strings.Split(text, "\n")
	if len(lines) <= limit {
		return text
	}
	return strings.Join(lines[:limit], "\n") + fmt.Sprintf("\n… and %d more lines", len(lines)-limit)
}

func FormatOpenAPIError(err error, message string) diag.Diagnostics {
	var diagnostics diag.Diagnostics

	if reason := APIErrorMessage(err); reason != "" {
		diagnostics.AddError(
			message,
			fmt.Sprintf("%v\nDetails: %s", err, truncateLines(reason, maxAPIErrorLines)),
		)
		return diagnostics
	}

	diagnostics.AddError(
		message,
		err.Error(),
	)

	return diagnostics
}
