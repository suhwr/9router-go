package db

import (
	"context"
	"fmt"
	"reflect"

	"9router/proxy/internal/log"
)

// SealResult reports what a migration pass did.
type SealResult struct {
	// Sealed is the number of connections whose credentials moved into the
	// sealed columns.
	Sealed int
	// Skipped names connections that were left alone, with the reason. A row
	// appears here when its payload is not a JSON object, when it holds no
	// whitelisted credential, or when sealing it failed.
	Skipped []string
}

func (r *Repo) MigratePlaintextCredentials(ctx context.Context) (SealResult, error) {
	var result SealResult
	if !r.sealingEnabled() {
		return result, nil
	}

	candidates, err := r.ListConnectionsNeedingSeal(ctx)
	if err != nil {
		return result, err
	}
	if len(candidates) == 0 {
		return result, nil
	}

	for _, c := range candidates {
		sealed, sErr := r.sealOnWrite(ctx, c.ID, c.Data)
		if sErr != nil {
			// One bad row must not stop the pass: the remaining connections
			// still need sealing, and this one keeps working plaintext.
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", c.ID, sErr))
			log.Warn("vault", "connection not sealed, left plaintext", "conn", c.ID, "error", sErr)
			continue
		}
		if sealed == c.Data {
			// Nothing was extracted, so this row is not actually a candidate;
			// listing it would overstate what the migration did.
			continue
		}
		// sealOnWrite returns the redacted payload; the row itself still holds
		// the credential until it is rewritten here. Prove first that the
		// sealed copy opens to the same thing, because no other copy remains.
		if err := r.verifySealed(ctx, c, sealed); err != nil {
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", c.ID, err))
			log.Warn("vault", "connection not sealed, left plaintext", "conn", c.ID, "error", err)
			continue
		}
		if _, wErr := r.db.ExecContext(ctx, `UPDATE providerConnections SET data = ? WHERE id = ?`, sealed, c.ID); wErr != nil {
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", c.ID, wErr))
			log.Warn("vault", "sealed credentials not redacted in place", "conn", c.ID, "error", wErr)
			continue
		}
		result.Sealed++
	}

	log.Info("vault", "plaintext credential migration", "sealed", result.Sealed, "skipped", len(result.Skipped))
	return result, nil
}

// verifySealed checks that the redacted payload plus the sealed columns read
// back as the row's original credentials.
func (r *Repo) verifySealed(ctx context.Context, c ConnectionSealCandidate, redacted string) error {
	_, columns, err := r.rawConnectionSnapshot(ctx, c.ID)
	if err != nil {
		return err
	}
	want, _ := decodeObject(c.Data)
	got, _ := decodeObject(r.openConnectionData(c.ID, redacted, columns))
	return sameFields("", want, got)
}

// sameFields allows got to hold more: a row that was partly sealed before
// brings its other credentials along.
func sameFields(path string, want, got map[string]any) error {
	for name, value := range want {
		if nested, ok := value.(map[string]any); ok {
			other, _ := got[name].(map[string]any)
			if err := sameFields(path+name+".", nested, other); err != nil {
				return err
			}
			continue
		}
		if !reflect.DeepEqual(got[name], value) {
			return fmt.Errorf("the sealed copy of %s does not read back", path+name)
		}
	}
	return nil
}

// ScrubDeletedSecrets rewrites the database file. SQLite leaves replaced rows in
// free pages, so a credential that was just encrypted or hashed can otherwise
// still be read out of the file.
func (r *Repo) ScrubDeletedSecrets(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, "VACUUM"); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}
