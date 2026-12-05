package agent

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/permission"
)

// joinTitles makes the test wait for sa's detached title generations
// before the env closes the database, so no title write still holds a
// connection when the zero-connection check runs.
func joinTitles(t *testing.T, sa SessionAgent) {
	t.Helper()
	if a, ok := sa.(*sessionAgent); ok {
		t.Cleanup(func() { a.titles.wait(10 * time.Second) })
	}
}

// newTestPermissionService is permission.NewPermissionService with the
// legacy skip flag expressed as its starting permission mode.
func newTestPermissionService(workingDir string, skip bool, allowedTools []string) permission.Service {
	svc := permission.NewPermissionService(workingDir, allowedTools, nil)
	if skip {
		svc.SetPermissionMode(permission.PermissionModeYolo)
	}
	return svc
}
