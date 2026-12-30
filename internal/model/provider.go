package model

import "time"

// ProviderInstance is a configured connection to an installed provider package.
// Config can contain secrets and must never be returned to API clients unredacted.
type ProviderInstance struct {
	ID        string            `json:"id"`
	PluginID  string            `json:"plugin_id"`
	Name      string            `json:"name"`
	Config    map[string]string `json:"config,omitempty"`
	Enabled   bool              `json:"enabled"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}
