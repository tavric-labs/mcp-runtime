package registrypush

import (
	"fmt"
	"regexp"
)

// maxTargetNameLength bounds the registry host plus repository path, matching
// the distribution reference grammar.
const maxTargetNameLength = 255

// targetPattern is the image reference grammar accepted for push targets:
// registry host (DNS name, IPv4 or bracketed IPv6, optional port), one or more
// lowercase repository path components, then an optional tag and digest. It
// follows the distribution reference grammar and admits no whitespace, quotes
// or shell metacharacters.
var targetPattern = regexp.MustCompile(`\A(` +
	`(?:[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?|\[[0-9A-Fa-f:]+\])(?::[0-9]{1,5})?` +
	`(?:/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)+` +
	`)` +
	`(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?` +
	`(?:@[A-Za-z][A-Za-z0-9]*(?:[-_+.][A-Za-z][A-Za-z0-9]*)*:[0-9A-Fa-f]{32,})?\z`)

// ValidateTarget reports whether target is a well-formed image reference with
// an explicit registry host. Callers must reject anything else before it
// reaches a helper pod. The target is not trimmed or normalized.
func ValidateTarget(target string) error {
	match := targetPattern.FindStringSubmatch(target)
	if match == nil {
		return fmt.Errorf("target must be an image reference of the form registry[:port]/repository[:tag][@digest]")
	}
	if len(match[1]) > maxTargetNameLength {
		return fmt.Errorf("target repository name must not exceed %d characters", maxTargetNameLength)
	}
	return nil
}
