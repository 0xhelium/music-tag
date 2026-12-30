package store

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/tagflow/music-tag/internal/model"
)

func (s *Store) CreateProviderInstance(inst model.ProviderInstance) (model.ProviderInstance, error) {
	now := time.Now().UTC()
	if inst.ID == "" {
		inst.ID = uuid.NewString()
	}
	if inst.Config == nil {
		inst.Config = map[string]string{}
	}
	inst.CreatedAt = now
	inst.UpdatedAt = now
	cfg, err := json.Marshal(inst.Config)
	if err != nil {
		return inst, err
	}
	_, err = s.db.Exec(`
INSERT INTO provider_instances(id, plugin_id, name, config_json, enabled, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, ?, ?)`,
		inst.ID, inst.PluginID, inst.Name, string(cfg), boolToInt(inst.Enabled), inst.CreatedAt, inst.UpdatedAt)
	return inst, err
}

func scanProviderInstanceRow(row interface{ Scan(...any) error }) (model.ProviderInstance, error) {
	var inst model.ProviderInstance
	var cfgJSON string
	var enabled int
	err := row.Scan(&inst.ID, &inst.PluginID, &inst.Name, &cfgJSON, &enabled, &inst.CreatedAt, &inst.UpdatedAt)
	if err != nil {
		return inst, err
	}
	inst.Enabled = enabled == 1
	inst.Config = map[string]string{}
	if cfgJSON != "" {
		_ = json.Unmarshal([]byte(cfgJSON), &inst.Config)
	}
	return inst, nil
}

func (s *Store) GetProviderInstance(id string) (*model.ProviderInstance, error) {
	row := s.db.QueryRow(`SELECT id, plugin_id, name, config_json, enabled, created_at, updated_at FROM provider_instances WHERE id = ?`, id)
	inst, err := scanProviderInstanceRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &inst, nil
}

func (s *Store) ListProviderInstances() ([]model.ProviderInstance, error) {
	rows, err := s.db.Query(`SELECT id, plugin_id, name, config_json, enabled, created_at, updated_at FROM provider_instances ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.ProviderInstance, 0)
	for rows.Next() {
		inst, err := scanProviderInstanceRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

func (s *Store) UpdateProviderInstance(inst model.ProviderInstance) error {
	if inst.Config == nil {
		inst.Config = map[string]string{}
	}
	cfg, err := json.Marshal(inst.Config)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE provider_instances SET name = ?, config_json = ?, enabled = ?, updated_at = ? WHERE id = ?`,
		inst.Name, string(cfg), boolToInt(inst.Enabled), time.Now().UTC(), inst.ID)
	return err
}

func (s *Store) DeleteProviderInstance(id string) error {
	_, err := s.db.Exec(`DELETE FROM provider_instances WHERE id = ?`, id)
	return err
}

func (s *Store) CountProviderInstancesByPlugin(pluginID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM provider_instances WHERE plugin_id = ?`, pluginID).Scan(&n)
	return n, err
}

// ProviderHasActiveWork reports whether an instance has resolving imports or
// unfinished download items/jobs.
func (s *Store) ProviderHasActiveWork(instanceID string) (bool, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM download_imports WHERE provider_id = ? AND status = 'resolving'`, instanceID).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	if err := s.db.QueryRow(`
SELECT COUNT(*) FROM download_items di
JOIN download_jobs dj ON dj.id = di.job_id
WHERE di.provider_id = ? AND dj.status IN ('queued', 'running', 'paused')
  AND di.status IN ('queued', 'running')`, instanceID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}
