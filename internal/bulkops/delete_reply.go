package bulkops

import (
	"regexp"
	"strings"
)

type DeleteBlockCategory string

const (
	DeleteBlockedPredefined DeleteBlockCategory = "predefined"
	DeleteBlockedReferenced DeleteBlockCategory = "referenced"
	DeleteBlockedInUse      DeleteBlockCategory = "in_use"
	DeleteBlockedUnresolved DeleteBlockCategory = "unresolved_reference"
)

type DeleteBlocker struct {
	Type string
	Name string
}

type DeleteBlock struct {
	Category   DeleteBlockCategory
	Reason     string
	ObjectType string
	Blockers   []DeleteBlocker
}

var (
	deleteReplyHeader     = regexp.MustCompile(`^Object\(s\) could not be deleted as they are (.+):$`)
	deleteReplyEntry      = regexp.MustCompile(`^([A-Za-z0-9_]+)\|([^|]*)\|(.*)$`)
	deleteReplyPredefined = regexp.MustCompile(`^Cannot delete ([A-Za-z0-9_]+) "([^"]*)"[\s\p{P}]+it is a predefined object$`)
	deleteReplyBlocker    = regexp.MustCompile(`^([A-Za-z0-9_]+)\|([^|]*)\|`)
	deleteReplyUnresolved = regexp.MustCompile(`^Cannot resolve object reference: ([A-Za-z0-9_]+) "([^"]*)" is missing from the database or import payload, but is referenced by ([A-Za-z0-9_]+) "([^"]*)"$`)
)

var deleteReplyCategories = map[string]DeleteBlockCategory{
	"predefined objects":          DeleteBlockedPredefined,
	"referenced by other objects": DeleteBlockedReferenced,
	"being used by users":         DeleteBlockedInUse,
}

var entryReasonPrefix = map[DeleteBlockCategory]string{
	DeleteBlockedReferenced: " could not be deleted as it was referenced by ",
	DeleteBlockedInUse:      " could not be deleted as it is being viewed by users ",
}

func ParseDeleteReply(message string, requested []string) (map[string]DeleteBlock, bool) {
	inRequest := make(map[string]bool, len(requested))
	for _, name := range requested {
		inRequest[name] = true
	}
	blocks := make(map[string]DeleteBlock)
	var category DeleteBlockCategory
	entries := 0
	record := func(name string, block DeleteBlock) bool {
		if !inRequest[name] {
			return false
		}
		if existing, seen := blocks[name]; seen && existing.Category != block.Category {
			return false
		}
		blocks[name] = block
		return true
	}

	for _, raw := range strings.Split(message, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if match := deleteReplyHeader.FindStringSubmatch(line); match != nil {
			known, ok := deleteReplyCategories[match[1]]
			if !ok || (category != "" && entries == 0) {
				return nil, false
			}
			category = known
			entries = 0
			continue
		}
		if match := deleteReplyPredefined.FindStringSubmatch(line); match != nil {
			if !record(match[2], DeleteBlock{Category: DeleteBlockedPredefined, Reason: "it is a predefined object", ObjectType: match[1]}) {
				return nil, false
			}
			continue
		}
		if match := deleteReplyUnresolved.FindStringSubmatch(line); match != nil {
			reason := "deleting it would leave " + match[3] + " \"" + match[4] + "\" with a reference to a missing object"
			if !record(match[2], DeleteBlock{Category: DeleteBlockedUnresolved, Reason: reason, ObjectType: match[1], Blockers: []DeleteBlocker{{Type: match[3], Name: match[4]}}}) {
				return nil, false
			}
			continue
		}
		match := deleteReplyEntry.FindStringSubmatch(line)
		if match == nil || category == "" {
			return nil, false
		}
		objectType, name, rest := match[1], match[2], match[3]
		var blockers []DeleteBlocker
		switch category {
		case DeleteBlockedPredefined:
			if strings.TrimSpace(rest) != "" {
				return nil, false
			}
			rest = "it is a predefined object"
		default:
			prefix := entryReasonPrefix[category]
			if !strings.HasPrefix(rest, prefix) {
				return nil, false
			}
			parsed, ok := parseDeleteBlockers(strings.TrimPrefix(rest, prefix))
			if !ok {
				return nil, false
			}
			blockers = parsed
			rest = strings.TrimSpace(rest)
		}
		if !record(name, DeleteBlock{Category: category, Reason: rest, ObjectType: objectType, Blockers: blockers}) {
			return nil, false
		}
		entries++
	}
	if category != "" && entries == 0 {
		return nil, false
	}
	if len(blocks) == 0 {
		return nil, false
	}
	return blocks, true
}

func parseDeleteBlockers(list string) ([]DeleteBlocker, bool) {
	var blockers []DeleteBlocker
	rest := strings.TrimSpace(list)
	for {
		match := deleteReplyBlocker.FindStringSubmatch(rest)
		if match == nil {
			return nil, false
		}
		blockers = append(blockers, DeleteBlocker{Type: match[1], Name: match[2]})
		rest = rest[len(match[0]):]
		if rest == "" {
			return blockers, true
		}
		if !strings.HasPrefix(rest, " and ") {
			return nil, false
		}
		rest = rest[len(" and "):]
	}
}
