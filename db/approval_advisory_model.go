package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/approvalreview"
)

const SettingAdvisoryModel = "approval_advisory_model"

var (
	ErrAdvisoryModelInvalid     = errors.New("invalid advisory model configuration")
	ErrAdvisoryModelKeyRequired = errors.New("System One API key is required")
	ErrAdvisoryModelEndpointKey = errors.New("changing the advisory endpoint requires a new API key")
)

// AdvisoryModelConfig is safe to return from the settings API. The credential
// is internal; only a nonsecret revision identifies it in a policy snapshot.
type AdvisoryModelConfig struct {
	Provider  string `json:"provider"`
	Endpoint  string `json:"endpoint"`
	Model     string `json:"model"`
	APIKeySet bool   `json:"api_key_set"`
	APIKey    string `json:"-"`
	Version   string `json:"-"`
}

type AdvisoryModelUpdate struct {
	Provider    string `json:"provider"`
	Endpoint    string `json:"endpoint"`
	Model       string `json:"model"`
	APIKey      string `json:"api_key,omitempty"`
	ClearAPIKey bool   `json:"clear_api_key,omitempty"`
}

// One settings row makes provider, destination, key and revision atomic.
type storedAdvisoryModel struct {
	Provider string `json:"provider"`
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
	APIKey   string `json:"api_key"`
	Version  string `json:"version"`
}

func defaultAdvisoryModel() storedAdvisoryModel {
	return storedAdvisoryModel{Provider: "llm", Endpoint: approvalreview.DefaultSystemOneEndpoint,
		Model: approvalreview.DefaultSystemOneModel, Version: "default"}
}

func (c storedAdvisoryModel) view() AdvisoryModelConfig {
	return AdvisoryModelConfig{Provider: c.Provider, Endpoint: c.Endpoint, Model: c.Model,
		APIKeySet: c.APIKey != "", APIKey: c.APIKey, Version: c.Version}
}

func validateAdvisoryModel(c storedAdvisoryModel) error {
	if c.Provider != "llm" && c.Provider != "system_one" {
		return ErrAdvisoryModelInvalid
	}
	if c.Model == "" || len(c.Model) > 256 || !utf8.ValidString(c.Model) ||
		strings.ContainsAny(c.Model, "\x00\r\n\t") || len(c.APIKey) > 4096 ||
		strings.ContainsAny(c.APIKey, "\x00\r\n\t") || c.Version == "" || len(c.Version) > 64 {
		return ErrAdvisoryModelInvalid
	}
	endpoint, err := approvalreview.NormalizeSystemOneEndpoint(c.Endpoint)
	if err != nil || endpoint != c.Endpoint {
		return ErrAdvisoryModelInvalid
	}
	if c.Provider == "system_one" && c.APIKey == "" {
		return ErrAdvisoryModelKeyRequired
	}
	return nil
}

func readAdvisoryModel(ctx context.Context, q advisoryQuerier, lock bool) (storedAdvisoryModel, error) {
	query := `SELECT CASE WHEN octet_length(value)<=16384 THEN value END FROM settings WHERE key=$1`
	if lock {
		query += " FOR UPDATE"
	}
	var raw sql.NullString
	err := q.QueryRowContext(ctx, query, SettingAdvisoryModel).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultAdvisoryModel(), nil
	}
	if err != nil {
		return storedAdvisoryModel{}, err
	}
	var c storedAdvisoryModel
	if !raw.Valid || json.Unmarshal([]byte(raw.String), &c) != nil {
		return c, ErrAdvisoryModelInvalid
	}
	return c, validateAdvisoryModel(c)
}

func (d *DB) ReadAdvisoryModelConfig(ctx context.Context) (AdvisoryModelConfig, error) {
	c, err := readAdvisoryModel(ctx, d, false)
	return c.view(), err
}

func (d *DB) SaveAdvisoryModelConfig(ctx context.Context, req AdvisoryModelUpdate) (AdvisoryModelConfig, error) {
	var empty AdvisoryModelConfig
	endpoint, err := approvalreview.NormalizeSystemOneEndpoint(req.Endpoint)
	if err != nil {
		return empty, ErrAdvisoryModelInvalid
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = approvalreview.DefaultSystemOneModel
	}
	key := strings.TrimSpace(req.APIKey)
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	initial, err := json.Marshal(defaultAdvisoryModel())
	if err != nil {
		return empty, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES($1,$2) ON CONFLICT(key) DO NOTHING`, SettingAdvisoryModel, string(initial)); err != nil {
		return empty, err
	}
	old, err := readAdvisoryModel(ctx, tx, true)
	if err != nil {
		return empty, err
	}
	if old.APIKey != "" && endpoint != old.Endpoint && key == "" && !req.ClearAPIKey {
		return empty, ErrAdvisoryModelEndpointKey
	}
	if key == "" && !req.ClearAPIKey {
		key = old.APIKey
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return empty, err
	}
	next := storedAdvisoryModel{Provider: req.Provider, Endpoint: endpoint, Model: model,
		APIKey: key, Version: hex.EncodeToString(nonce[:])}
	if err := validateAdvisoryModel(next); err != nil {
		return empty, err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return empty, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE settings SET value=$2,updated_at=now() WHERE key=$1`, SettingAdvisoryModel, string(raw)); err != nil {
		return empty, err
	}
	if err := tx.Commit(); err != nil {
		return empty, err
	}
	return next.view(), nil
}
