package semanticcache

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

// flipSealer is reversible and unmistakable: what it sealed cannot be read, and
// what it did not seal cannot be opened.
type flipSealer struct{}

func flip(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		out[i] = c ^ 0xff
	}
	return out
}

func (flipSealer) SealCachedAnswer(b []byte) ([]byte, error) {
	return append([]byte("sealed:"), flip(b)...), nil
}

func (flipSealer) OpenCachedAnswer(b []byte) ([]byte, error) {
	rest, ok := bytes.CutPrefix(b, []byte("sealed:"))
	if !ok {
		return nil, errors.New("not sealed")
	}
	return flip(rest), nil
}

func TestCachedAnswersAreSealedOnDisk(t *testing.T) {
	db, cleanup := setupTestSQLite(t)
	defer cleanup()
	store := NewPersistentStore(db, 10, time.Hour, flipSealer{})
	if err := store.Put(t.Context(), "k", Entry{Key: "k", Model: "m", ResponseBody: []byte("private answer"), StoredAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	var stored []byte
	if err := db.QueryRow(`SELECT responseBody FROM semanticCacheEntries WHERE key = 'k'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, []byte("private")) {
		t.Errorf("the answer is readable on disk: %q", stored)
	}
	if _, err := db.Exec(`INSERT INTO semanticCacheEntries (key, model, responseBody, contentType, storedAt, hitCount, tokensSaved)
		VALUES ('broken', 'm', 'other key', '', ?, 0, 0)`, formatStoredAt(time.Now())); err != nil {
		t.Fatal(err)
	}

	restarted := NewPersistentStore(db, 10, time.Hour, flipSealer{})
	if e, ok := restarted.Get(t.Context(), "k"); !ok || string(e.ResponseBody) != "private answer" {
		t.Errorf("after a restart: %q %v", e.ResponseBody, ok)
	}
	if _, ok := restarted.Get(t.Context(), "broken"); ok {
		t.Error("an answer that cannot be opened was served")
	}
}
