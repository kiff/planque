package planque

import (
	"runtime/debug"
	"testing"
)

// /healthz names the commit the binary was built from, which a deploy and a
// rollback read back; nothing when the build doesn't say.
func TestTheBuildsCommitIsItsVCSRevision(t *testing.T) {
	info := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: "0123456789abcdef0123456789abcdef01234567"}}}
	if got := commitIn(info); got != "0123456789abcdef0123456789abcdef01234567" {
		t.Errorf("commit: %q", got)
	}
	if got := commitIn(&debug.BuildInfo{}); got != "" {
		t.Errorf("no revision: %q", got)
	}
}
