package planque

import "runtime/debug"

// buildCommit is the git commit this binary was built from (vcs.revision in
// its build info), so /healthz names the code live: a deploy, or a rollback
// to an earlier version, is read back by it. "" when the build says nothing
// (a test binary).
func buildCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return commitIn(info)
}

func commitIn(info *debug.BuildInfo) string {
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return s.Value
		}
	}
	return ""
}
