package updater

import (
	"runtime/debug"
	"testing"
)

func TestCommitComesFromTheBuildUnlessSet(t *testing.T) {
	info := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: "4a75695c0123456789"}}}
	if got := commitFromBuild(info); got != "4a75695c0123456789" {
		t.Errorf("commit = %q", got)
	}
	if got := commitFromBuild(nil); got != "" {
		t.Errorf("commit without build info = %q", got)
	}
	t.Cleanup(func() { Commit = "" })
	Commit = "abcdef0123456789"
	if got := ShortCommit(); got != "abcdef01" {
		t.Errorf("ShortCommit() = %q", got)
	}
	if got := GetCachedInfo().Commit; got != "abcdef01" {
		t.Errorf("reported commit = %q", got)
	}
}
