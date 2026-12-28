package db

import (
	"testing"
	"time"
)

func TestBlocklistSurvivesADatabaseOutage(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()
	repo := NewRepo(database)
	if _, err := repo.BlockIP("198.51.100.55", "", "", "admin"); err != nil {
		t.Fatal(err)
	}
	if blocked, err := repo.IsIPBlocked("198.51.100.55"); err != nil || !blocked {
		t.Fatalf("blocked = %v, %v", blocked, err)
	}
	previous := blockedIPCacheTTL
	blockedIPCacheTTL = time.Nanosecond
	t.Cleanup(func() { blockedIPCacheTTL = previous })
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	if blocked, err := repo.IsIPBlocked("198.51.100.55"); err != nil || !blocked {
		t.Errorf("the outage lifted the block: %v, %v", blocked, err)
	}
}
