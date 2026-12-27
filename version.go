package mj

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var releaseVersion string

// Version returns the same release identifier used to tag the channel image.
func Version() string {
	return strings.TrimSpace(releaseVersion)
}
