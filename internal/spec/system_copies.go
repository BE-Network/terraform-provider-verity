package spec

import (
	"regexp"
	"strings"
)

type SystemCopies string

const (
	SystemCopiesNone       SystemCopies = ""
	SystemCopiesIndentured SystemCopies = "indentured"
)

const IndenturedMarker = "_indentured_"

func IsSystemCopyName(name string) bool {
	return strings.HasPrefix(name, "~")
}

func IndenturedOriginal(copyName, owner string) (string, bool) {
	pattern := regexp.MustCompile(`^(.+)` + regexp.QuoteMeta(IndenturedMarker+owner) + `(_\d+_\d+)?$`)
	match := pattern.FindStringSubmatch(strings.TrimPrefix(copyName, "~"))
	if match == nil || strings.TrimSpace(match[1]) == "" {
		return "", false
	}
	return match[1], true
}
