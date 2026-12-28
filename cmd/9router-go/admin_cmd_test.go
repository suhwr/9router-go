package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
)

func TestSetDashboardPassword(t *testing.T) {
	database, err := db.OpenDatabase(filepath.Join(t.TempDir(), "data.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec(`CREATE TABLE IF NOT EXISTS settings (id INTEGER PRIMARY KEY, data TEXT)`); err != nil {
		t.Fatal(err)
	}
	repo := db.NewRepo(database)
	if err := setDashboardPassword(repo, "short"); err == nil {
		t.Error("a short password was accepted")
	}
	for want := 1; want <= 2; want++ {
		if err := setDashboardPassword(repo, "a-long-enough-one"); err != nil {
			t.Fatal(err)
		}
		raw, err := repo.GetSettingsRaw()
		if err != nil {
			t.Fatal(err)
		}
		stored, _ := raw["password"].(string)
		if !auth.VerifyPassword("a-long-enough-one", stored) {
			t.Error("the stored verifier does not match")
		}
		if got := auth.SessionTokenVersion(raw); got != want {
			t.Errorf("token version = %d, want %d so older sessions end", got, want)
		}
	}
}

// Pointing the command at the wrong directory must fail, not create a new
// database and claim the password was changed.
func TestResetPasswordRefusesMissingDatabase(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nowhere", "data.sqlite")
	t.Setenv("DATA_DIR", filepath.Dir(missing))
	t.Setenv("DATABASE_PATH", missing)
	app := newApp("9router-go")
	var out bytes.Buffer
	app.Writer = &out
	if err := app.Run([]string{"9router-go", "reset-password"}); err == nil {
		t.Error("the command succeeded without a database")
	}
	if strings.Contains(out.String(), "New dashboard password") {
		t.Error("a password was printed for a database that does not exist")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("the command created a database")
	}
}
