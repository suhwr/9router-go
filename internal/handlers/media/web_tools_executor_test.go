package media

import (
	"os"
	"strings"
	"testing"

	"9router/proxy/internal/db"
	"9router/proxy/internal/dbtest"
)

func TestFormatSearchToolOutput_HandlesStandardAndVendorShapes(t *testing.T) {
	agPayload := []byte(`{
		"provider": "antigravity",
		"query": "cuaca jakarta",
		"answer": {"source": "antigravity", "text": "Cuaca Jakarta hari ini cerah berawan 31C."},
		"results": [
			{"title": "BMKG Jakarta", "url": "https://bmkg.go.id/jakarta", "snippet": "Suhu 31 derajat celcius, cerah berawan."}
		]
	}`)
	out := formatSearchToolOutput(agPayload, 5)
	if !strings.Contains(out, "cerah berawan 31C") || !strings.Contains(out, "BMKG Jakarta") || !strings.Contains(out, "https://bmkg.go.id/jakarta") {
		t.Fatalf("unexpected formatted search output:\n%s", out)
	}

	serperPayload := []byte(`{
		"organic": [
			{"title": "CoinDesk", "link": "https://coindesk.com/btc", "snippet": "BTC trades at $99,500."}
		]
	}`)
	serperOut := formatSearchToolOutput(serperPayload, 5)
	if !strings.Contains(serperOut, "CoinDesk") || !strings.Contains(serperOut, "$99,500") {
		t.Fatalf("unexpected serper formatted output:\n%s", serperOut)
	}
}

func TestFormatFetchToolOutput_HandlesMarkdownAndJSON(t *testing.T) {
	plain := formatFetchToolOutput("https://example.com", []byte("# Hello World\nBody content here."))
	if !strings.Contains(plain, "https://example.com") || !strings.Contains(plain, "Body content here.") {
		t.Fatalf("unexpected plain fetch output: %s", plain)
	}

	jinaJSON := formatFetchToolOutput("https://example.com/docs", []byte(`{"data":{"title":"Docs","content":"API guide text"}}`))
	if !strings.Contains(jinaJSON, "Title: Docs") || !strings.Contains(jinaJSON, "API guide text") {
		t.Fatalf("unexpected JSON fetch output: %s", jinaJSON)
	}
}

func TestDefaultWebSearchModel_AutoDetectsAntigravityWhenNoSearchCombo(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "test_media_wt_*.sqlite")
	if err != nil {
		t.Fatalf("create temp sqlite: %v", err)
	}
	tmpPath := tmpFile.Name()
	tmpFile.Close()
	defer os.Remove(tmpPath)

	database, err := db.OpenDatabase(tmpPath)
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	defer database.Close()

	if err := dbtest.CreateTables(database); err != nil {
		t.Fatalf("CreateTables: %v", err)
	}

	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('ag-1', 'antigravity', 'oauth', 'AG 1', 1, 1, '{}', '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`); err != nil {
		t.Fatalf("seed antigravity connection: %v", err)
	}

	repo := db.NewRepo(database)
	h := NewMediaHandler(repo, nil, nil)
	if got := h.defaultWebSearchModel(); got != "antigravity/search" {
		t.Fatalf("expected defaultWebSearchModel to auto-detect antigravity/search, got %q", got)
	}
}
