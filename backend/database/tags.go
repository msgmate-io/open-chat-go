package database

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	// MaxTagsPerTarget caps how many tags a single user, contact or bot may carry.
	MaxTagsPerTarget = 24
	// MaxTagLength caps the length of a single tag.
	MaxTagLength = 48
	// IntegrationTagPrefix marks tags that the backend derives for bots that were
	// bootstrapped from a compiled integration (open-chat-go-ci#1649).
	IntegrationTagPrefix = "integration:"
)

// ErrReservedTag is returned when a self-service tag write tries to claim a
// backend-managed tag: "integration:" labels belong to the runtime.
var ErrReservedTag = errors.New("tags starting with \"integration:\" are managed automatically")

var (
	tagChars  = regexp.MustCompile(`^[a-z0-9._:/-]+$`)
	slugDrops = regexp.MustCompile(`[^a-z0-9]+`)
)

func tagAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// NormalizeTag canonicalizes a single tag: lowercase, trimmed, and limited to
// letters, digits and the separators '.', '_', '-', ':' and '/'.
func NormalizeTag(raw string) (string, error) {
	tag := strings.ToLower(strings.TrimSpace(raw))
	tag = strings.TrimSpace(strings.TrimPrefix(tag, "#"))
	if tag == "" {
		return "", errors.New("tag must not be empty")
	}
	if len(tag) > MaxTagLength {
		return "", fmt.Errorf("tag %q must be at most %d characters", tag, MaxTagLength)
	}
	if !tagChars.MatchString(tag) {
		return "", fmt.Errorf("tag %q may only contain letters, digits and '.', '_', '-', ':' or '/'", tag)
	}
	if !tagAlnum(tag[0]) || !tagAlnum(tag[len(tag)-1]) {
		return "", fmt.Errorf("tag %q must start and end with a letter or digit", tag)
	}
	return tag, nil
}

// NormalizeTagsLenient canonicalizes and de-duplicates a list of tags, silently
// dropping invalid entries. The result is sorted and always non-nil.
func NormalizeTagsLenient(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, candidate := range raw {
		tag, err := NormalizeTag(candidate)
		if err != nil {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	sort.Strings(out)
	return out
}

// NormalizeTags strictly validates a full tag set (used for API writes).
func NormalizeTags(raw []string) (StringSliceJSON, error) {
	if len(raw) > MaxTagsPerTarget {
		return nil, fmt.Errorf("at most %d tags are allowed", MaxTagsPerTarget)
	}
	for _, candidate := range raw {
		if _, err := NormalizeTag(candidate); err != nil {
			return nil, err
		}
	}
	return StringSliceJSON(NormalizeTagsLenient(raw)), nil
}

// SelfServiceTags validates a user supplied tag set and rejects the
// backend-managed "integration:" labels.
func SelfServiceTags(raw []string) (StringSliceJSON, error) {
	tags, err := NormalizeTags(raw)
	if err != nil {
		return nil, err
	}
	for _, tag := range tags {
		if IsIntegrationTag(tag) {
			return nil, ErrReservedTag
		}
	}
	return tags, nil
}

// AddTag adds one canonical tag to an existing set.
func AddTag(existing StringSliceJSON, raw string) (StringSliceJSON, error) {
	tag, err := NormalizeTag(raw)
	if err != nil {
		return nil, err
	}
	if HasTag(existing, tag) {
		return StringSliceJSON(NormalizeTagsLenient(existing)), nil
	}
	tags := NormalizeTagsLenient(existing)
	if len(tags) >= MaxTagsPerTarget {
		return nil, fmt.Errorf("at most %d tags are allowed", MaxTagsPerTarget)
	}
	tags = append(tags, tag)
	sort.Strings(tags)
	return StringSliceJSON(tags), nil
}

// RemoveTag removes a tag from an existing set (no-op when absent).
func RemoveTag(existing StringSliceJSON, raw string) StringSliceJSON {
	tag, err := NormalizeTag(raw)
	if err != nil {
		return StringSliceJSON(NormalizeTagsLenient(existing))
	}
	kept := make([]string, 0, len(existing))
	for _, candidate := range NormalizeTagsLenient(existing) {
		if candidate == tag {
			continue
		}
		kept = append(kept, candidate)
	}
	return StringSliceJSON(kept)
}

// HasTag reports whether the set contains the given tag.
func HasTag(existing StringSliceJSON, raw string) bool {
	tag, err := NormalizeTag(raw)
	if err != nil {
		return false
	}
	for _, candidate := range existing {
		if normalized, normalizeErr := NormalizeTag(candidate); normalizeErr == nil && normalized == tag {
			return true
		}
	}
	return false
}

// IsIntegrationTag reports whether the tag is backend-managed.
func IsIntegrationTag(tag string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(tag)), IntegrationTagPrefix)
}

// IntegrationTag derives the automatic "integration:<name>" label for bots that
// were registered through a compiled integration.
func IntegrationTag(name string) string {
	slug := slugDrops.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return ""
	}
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	return IntegrationTagPrefix + slug
}

// TagMatchesFilter reports whether a tag set matches a filter. A filter ending
// in '*' is treated as a prefix match.
func TagMatchesFilter(tags []string, filter string) bool {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return true
	}
	prefix := strings.TrimSuffix(filter, "*")
	for _, tag := range NormalizeTagsLenient(tags) {
		if tag == filter || strings.HasPrefix(tag, prefix) {
			return true
		}
	}
	return false
}
