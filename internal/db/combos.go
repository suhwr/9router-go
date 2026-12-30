package db

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"fmt"
	"sort"
	"strings"
	"time"

	"9router/proxy/internal/models"
)

const comboColumns = `id, name, kind, models, customPrompt, createdAt, updatedAt`

const defaultComboStrategy = "fallback"

func scanCombo(scan func(dest ...any) error, combo *models.Combo) error {
	return scan(&combo.ID, &combo.Name, &combo.Kind, &combo.Models, &combo.CustomPrompt, &combo.CreatedAt, &combo.UpdatedAt)
}

func resolveComboStrategy(combo *models.Combo, s *SettingsData) {
	combo.Strategy = defaultComboStrategy
	if s == nil {
		return
	}
	if cs, ok := s.ComboStrategies[combo.Name]; ok && cs.Strategy != "" {
		combo.Strategy = cs.Strategy
		return
	}
	if s.ComboStrategy != "" {
		combo.Strategy = s.ComboStrategy
	}
}

// Default web search / web fetch singleton combo names and IDs.
const (
	DefaultSearchComboID   = "default-search-combo"
	DefaultSearchComboName = "search-combo"
	DefaultFetchComboID    = "default-fetch-combo"
	DefaultFetchComboName  = "fetch-combo"
)

// EnsureDefaultWebCombos seeds the singleton default webSearch (`search-combo`)
// and webFetch (`fetch-combo`) rows when absent, without overwriting existing
// operator configuration. Safe to run on every startup.
func EnsureDefaultWebCombos(database *sql.DB) error {
	if database == nil {
		return nil
	}
	defaults := []struct {
		id     string
		name   string
		kind   string
		models string
	}{
		{
			id:     DefaultSearchComboID,
			name:   DefaultSearchComboName,
			kind:   "webSearch",
			models: `["antigravity/search","gemini/search","bing/search","duckduckgo/search"]`,
		},
		{
			id:     DefaultFetchComboID,
			name:   DefaultFetchComboName,
			kind:   "webFetch",
			models: `["direct/fetch","jina-reader/fetch"]`,
		},
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, d := range defaults {
		var existing string
		err := database.QueryRow(
			`SELECT id FROM combos WHERE name = ? OR kind = ? LIMIT 1`,
			d.name, d.kind,
		).Scan(&existing)
		if err == nil && existing != "" {
			continue
		}
		if err != nil && !isNoRows(err) {
			return err
		}
		_, err = database.Exec(
			`INSERT INTO combos (id, name, kind, models, customPrompt, createdAt, updatedAt) VALUES (?, ?, ?, ?, '', ?, ?)`,
			d.id, d.name, d.kind, d.models, now, now,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Repo) loadCombosSnapshot() (*combosSnapshot, bool) {
	if r == nil || r.epochs == nil {
		return nil, false
	}
	ep := r.epochs.Combos.Load()
	now := time.Now().UnixNano()
	if s := r.combosSnap.Load(); s != nil && s.epoch == ep && now-s.loadedAt < epochCacheSafetyTTL {
		return s, true
	}
	epBefore := r.epochs.Combos.Load()
	rows, err := r.db.Query("SELECT " + comboColumns + " FROM combos ORDER BY createdAt ASC")
	if err != nil {
		return nil, false
	}
	var all []*models.Combo
	for rows.Next() {
		var combo models.Combo
		if err := scanCombo(rows.Scan, &combo); err != nil {
			rows.Close()
			return nil, false
		}
		all = append(all, &combo)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, false
	}
	rows.Close()

	byName := make(map[string]*models.Combo, len(all))
	byID := make(map[string]*models.Combo, len(all))
	for _, c := range all {
		byName[c.Name] = c
		byID[c.ID] = c
	}
	snap := &combosSnapshot{
		epoch:    epBefore,
		loadedAt: time.Now().UnixNano(),
		all:      all,
		byName:   byName,
		byID:     byID,
	}
	if r.epochs.Combos.Load() == epBefore {
		r.combosSnap.Store(snap)
	}
	return snap, true
}

// GetComboByName retrieves a combo configuration by its name.
func (r *Repo) GetComboByName(name string) (*models.Combo, error) {
	return r.GetComboByNameForRequest(context.Background(), name)
}

func (r *Repo) GetComboByNameForRequest(ctx context.Context, name string) (*models.Combo, error) {
	if snap, ok := r.loadCombosSnapshot(); ok {
		c, found := snap.byName[name]
		if !found || c == nil {
			return nil, nil
		}
		cp := *c
		resolveComboStrategy(&cp, r.SettingsSharedForRequest(ctx))
		return &cp, nil
	}
	var combo models.Combo
	err := scanCombo(r.db.QueryRow(
		"SELECT "+comboColumns+" FROM combos WHERE name = ? LIMIT 1",
		name,
	).Scan, &combo)

	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	resolveComboStrategy(&combo, r.SettingsSharedForRequest(ctx))
	return &combo, nil
}

func (r *Repo) GetComboById(id string) (*models.Combo, error) {
	return r.GetComboByIdForRequest(context.Background(), id)
}

func (r *Repo) GetComboByIdForRequest(ctx context.Context, id string) (*models.Combo, error) {
	if snap, ok := r.loadCombosSnapshot(); ok {
		c, found := snap.byID[id]
		if !found || c == nil {
			return nil, nil
		}
		cp := *c
		resolveComboStrategy(&cp, r.SettingsSharedForRequest(ctx))
		return &cp, nil
	}
	var combo models.Combo
	err := scanCombo(r.db.QueryRow(
		"SELECT "+comboColumns+" FROM combos WHERE id = ? LIMIT 1",
		id,
	).Scan, &combo)

	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	resolveComboStrategy(&combo, r.SettingsSharedForRequest(ctx))
	return &combo, nil
}

func (r *Repo) GetCombos() ([]*models.Combo, error) {
	if snap, ok := r.loadCombosSnapshot(); ok {
		settings, _ := r.GetSettings()
		out := make([]*models.Combo, len(snap.all))
		for i, c := range snap.all {
			cp := *c
			resolveComboStrategy(&cp, settings)
			out[i] = &cp
		}
		return out, nil
	}
	rows, err := r.db.Query("SELECT " + comboColumns + " FROM combos ORDER BY createdAt ASC")
	if err != nil {
		return nil, err
	}
	// Drain and close the rows BEFORE reading settings: holding an open rows set
	// occupies one pooled connection (MaxOpenConns is 4), so a nested query
	// here could deadlock the whole pool once four concurrent callers pile up.
	var combos []*models.Combo
	for rows.Next() {
		var combo models.Combo
		if err := scanCombo(rows.Scan, &combo); err != nil {
			rows.Close()
			return nil, err
		}
		combos = append(combos, &combo)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	settings, _ := r.GetSettings()

	// Strategy resolution runs after the rows are closed so the nested settings
	// read can never hold two pooled connections at once.
	for _, combo := range combos {
		resolveComboStrategy(combo, settings)
	}
	return combos, nil
}

// ParseComboModels parses a combo's Models JSON string into a list of models.ComboModel.
// Supports both string arrays and object arrays. Models without an explicit weight default to 1.
func ParseComboModels(modelsJSON string) ([]models.ComboModel, error) {
	if strings.TrimSpace(modelsJSON) == "" {
		return nil, nil
	}
	var cms []models.ComboModel
	if err := json.Unmarshal([]byte(modelsJSON), &cms); err != nil {
		return nil, err
	}
	return cms, nil
}

// ParseComboModelNames parses a combo's Models JSON string and returns just the model name strings.
func ParseComboModelNames(modelsJSON string) ([]string, error) {
	cms, err := ParseComboModels(modelsJSON)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(cms))
	for i, m := range cms {
		names[i] = m.Model
	}
	return names, nil
}

// ParseComboModelWeights parses a combo's Models JSON string and returns a map of model name to weight.
func ParseComboModelWeights(modelsJSON string) (map[string]int, error) {
	cms, err := ParseComboModels(modelsJSON)
	if err != nil {
		return nil, err
	}
	weights := make(map[string]int, len(cms))
	for _, m := range cms {
		if m.Model != "" {
			weights[m.Model] = m.Weight
		}
	}
	return weights, nil
}

func (r *Repo) GetComboModels(name string) ([]models.ComboModel, error) {
	combo, err := r.GetComboByName(name)
	if err != nil || combo == nil {
		return nil, err
	}
	return ParseComboModels(combo.Models)
}

// SplitWildcardMember reports whether a combo member is spelled as a routing
// wildcard (issue #2722): "*" catches any provider, "provider/*" catches any
// model of one provider. It returns the provider id, empty for the bare "*".
// A deeper slash ("a/b/*") or an empty model half stays a literal entry.
func SplitWildcardMember(entry string) (provider string, wildcard bool) {
	e := strings.TrimSpace(entry)
	if e == "*" {
		return "", true
	}
	prefix, model, ok := strings.Cut(e, "/")
	if !ok || model != "*" || prefix == "" || strings.Contains(prefix, "/") {
		return "", false
	}
	return prefix, true
}

func (r *Repo) ComboWildcardMembers(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT models FROM combos`)
	if err != nil {
		return nil, fmt.Errorf("combo wildcard members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]bool{}
	var scoped, bare []string
	for rows.Next() {
		var modelsJSON string
		if err := rows.Scan(&modelsJSON); err != nil {
			return nil, fmt.Errorf("scan combo models: %w", err)
		}
		names, perr := ParseComboModelNames(modelsJSON)
		if perr != nil {
			continue
		}
		for _, name := range names {
			provider, wildcard := SplitWildcardMember(name)
			if !wildcard || seen[name] {
				continue
			}
			seen[name] = true
			if provider == "" {
				bare = append(bare, name)
				continue
			}
			scoped = append(scoped, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("combo wildcard members: %w", err)
	}
	sort.Strings(scoped)
	return append(scoped, bare...), nil
}
