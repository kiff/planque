package planque

import (
	"runtime/debug"

	"github.com/kiff/cloud/contract"
)

// contractModule is KIFF's connection contract, which planque builds against
// at the pin in its go.mod.
const contractModule = "github.com/kiff/cloud/contract"

// The module is in every binary that serves /healthz, so the version it
// reports is the one the binary runs.
var _ = contract.Check

// contractVersion is the contract module's version in this binary's build:
// /healthz says it, so KIFF's deploy can check the KIFF it ships is at or
// after it. "" when the build says nothing (a test binary).
func contractVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return contractVersionIn(info)
}

func contractVersionIn(info *debug.BuildInfo) string {
	for _, d := range info.Deps {
		if d.Path != contractModule {
			continue
		}
		if d.Replace != nil {
			return d.Replace.Version
		}
		return d.Version
	}
	return ""
}
