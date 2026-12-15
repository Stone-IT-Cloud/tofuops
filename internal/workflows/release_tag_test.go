package workflows

import (
	"path/filepath"
	"strings"
	"testing"
)

// remoteTagCommit returns the commit a tag of origin points at, dereferencing
// an annotated tag, or "" when origin has no such tag.
func remoteTagCommit(t *testing.T, dir, tag string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(gitOutput(t, dir, "ls-remote", "--tags", "origin")), "\n")
	peeled := map[string]string{}
	direct := map[string]string{}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		switch fields[1] {
		case "refs/tags/" + tag + "^{}":
			peeled[tag] = fields[0]
		case "refs/tags/" + tag:
			direct[tag] = fields[0]
		}
	}
	if sha := peeled[tag]; sha != "" {
		return sha
	}
	return direct[tag]
}

// commitReadme commits a README change and returns the new commit.
func commitReadme(t *testing.T, dir, content, subject string) string {
	t.Helper()
	writeTemp(t, filepath.Join(dir, "README.md"), content)
	gitRun(t, dir, "add", "README.md")
	gitRun(t, dir, "commit", "-q", "-m", subject)
	return strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
}

// TestPublishReleaseTagScriptMovesTheMajorTag covers spec S5: each release
// force-moves the moving major tag (v0 for v0.x.y, v1 for v1.x.y) to the
// released commit and leaves the version tags and the previous major alone.
func TestPublishReleaseTagScriptMovesTheMajorTag(t *testing.T) {
	dir, first := initRepoWithRemote(t, []string{"v0.3.4"}, "fix: next")
	if code, output := runPublishTag(t, dir, first); code != 0 || !strings.Contains(output, "version=v0.3.5") {
		t.Fatalf("first run: exit %d, output = %q; want version=v0.3.5", code, output)
	}
	if got := remoteTagCommit(t, dir, "v0"); got != first {
		t.Errorf("origin tag v0 = %q, want the v0.3.5 commit %s", got, first)
	}

	second := commitReadme(t, dir, "second change\n", "fix: second")
	if code, output := runPublishTag(t, dir, second); code != 0 || !strings.Contains(output, "version=v0.3.6") {
		t.Fatalf("second run: exit %d, output = %q; want version=v0.3.6", code, output)
	}
	if got := remoteTagCommit(t, dir, "v0"); got != second {
		t.Errorf("origin tag v0 = %q, want the v0.3.6 commit %s", got, second)
	}
	if got := remoteTagCommit(t, dir, "v0.3.5"); got != first {
		t.Errorf("origin tag v0.3.5 = %q, want it untouched at %s", got, first)
	}
}

// TestPublishReleaseTagScriptKeepsTheMajorTagOnARerun covers the rerun of a
// release whose tag was pushed but whose artifacts failed: the tag is reused
// and the major tag stays on the released commit.
func TestPublishReleaseTagScriptKeepsTheMajorTagOnARerun(t *testing.T) {
	dir, head := initRepoWithRemote(t, []string{"v0.3.4"}, "fix: next")
	if code, output := runPublishTag(t, dir, head); code != 0 {
		t.Fatalf("first run: exit %d (%s)", code, output)
	}

	code, output := runPublishTag(t, dir, head)
	if code != 0 || !strings.Contains(output, "reusing tag v0.3.5") {
		t.Fatalf("rerun: exit %d, output = %q; want the pushed tag reused", code, output)
	}
	if got := remoteTagCommit(t, dir, "v0"); got != head {
		t.Errorf("origin tag v0 after the rerun = %q, want %s", got, head)
	}
}

// TestPublishReleaseTagScriptBumpsTheMajorTagOnABreakingChange covers the major
// bump: v1.0.0 publishes v1 and leaves v0 on the last v0 release.
func TestPublishReleaseTagScriptBumpsTheMajorTagOnABreakingChange(t *testing.T) {
	dir, first := initRepoWithRemote(t, []string{"v0.3.4"}, "fix: next")
	if code, output := runPublishTag(t, dir, first); code != 0 || !strings.Contains(output, "version=v0.3.5") {
		t.Fatalf("first run: exit %d, output = %q; want version=v0.3.5", code, output)
	}

	third := commitReadme(t, dir, "breaking change\n", "feat!: next major")
	if code, output := runPublishTag(t, dir, third); code != 0 || !strings.Contains(output, "version=v1.0.0") {
		t.Fatalf("major run: exit %d, output = %q; want version=v1.0.0", code, output)
	}
	if got := remoteTagCommit(t, dir, "v1"); got != third {
		t.Errorf("origin tag v1 = %q, want the v1.0.0 commit %s", got, third)
	}
	if got := remoteTagCommit(t, dir, "v0"); got != first {
		t.Errorf("origin tag v0 = %q, want it left at the last v0 release %s", got, first)
	}
}

// TestPublishReleaseTagScriptNeverMovesTheMajorTagBackwards covers the race
// between two concurrent releases: a release whose commit is behind the
// current major tag target leaves the major tag where the newer release put it.
func TestPublishReleaseTagScriptNeverMovesTheMajorTagBackwards(t *testing.T) {
	dir, older := initRepoWithRemote(t, []string{"v0.3.4"}, "fix: next")
	newer := commitReadme(t, dir, "newer change\n", "fix: later")
	gitRun(t, dir, "tag", "-a", "v0", "-m", "Release v0", newer)
	gitRun(t, dir, "push", "--quiet", "origin", "refs/tags/v0")
	gitRun(t, dir, "checkout", "-q", older)

	code, output := runPublishTag(t, dir, older)
	if code != 0 || !strings.Contains(output, "version=v0.3.5") {
		t.Fatalf("exit %d, output = %q; want version=v0.3.5", code, output)
	}
	if !strings.Contains(output, "leaving it in place") {
		t.Errorf("output = %q, want it to report that the newer major tag target is kept", output)
	}
	if got := remoteTagCommit(t, dir, "v0"); got != newer {
		t.Errorf("origin tag v0 = %q, want the newer commit %s kept", got, newer)
	}
}
