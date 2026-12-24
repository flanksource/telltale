package main

import (
	"runtime/debug"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// releaseVersion is the version the linker set. `go install` sets none, but
// records which release it installed.
func releaseVersion(linked string, info *debug.BuildInfo) string {
	if linked != "dev" || info == nil {
		return linked
	}
	installed := info.Main.Version
	if !semver.IsValid(installed) || semver.Build(installed) != "" || module.IsPseudoVersion(installed) {
		return linked
	}
	return installed
}
