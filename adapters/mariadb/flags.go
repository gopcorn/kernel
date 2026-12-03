// adapters/mariadb/flags.go

package mariadb

import (
	"context"
	"fmt"
)

// Flags is a FlagStore that keeps feature flags in MariaDB or MySQL, so every
// kernel sharing the database sees the same switches. It satisfies
// kernel.FlagStore without importing the kernel package.
type Flags struct{ s *Storage }

func NewFlags(s *Storage) *Flags { return &Flags{s: s} }

// Setup creates the kernel's own database and the flags table.
func (f *Flags) Setup(ctx context.Context) error {
	for _, q := range []string{
		"CREATE DATABASE IF NOT EXISTS `kernel_system`",
		"CREATE TABLE IF NOT EXISTS `kernel_system`.flags (" +
			"feature VARCHAR(64) NOT NULL PRIMARY KEY, enabled BOOLEAN NOT NULL, " +
			"updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP)",
		"CREATE TABLE IF NOT EXISTS `kernel_system`.settings (" +
			"k VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL PRIMARY KEY, v VARCHAR(255) NOT NULL, " +
			"updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP)",
	} {
		if _, err := f.s.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("flags setup: %w", err)
		}
	}
	return nil
}

func (f *Flags) Load(ctx context.Context) (map[string]bool, error) {
	rows, err := f.s.db.QueryContext(ctx, "SELECT feature, enabled FROM `kernel_system`.flags")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		var on bool
		if err := rows.Scan(&name, &on); err != nil {
			return nil, err
		}
		out[name] = on
	}
	return out, rows.Err()
}

func (f *Flags) Save(ctx context.Context, feature string, enabled bool) error {
	_, err := f.s.db.ExecContext(ctx,
		"INSERT INTO `kernel_system`.flags (feature, enabled) VALUES (?, ?) ON DUPLICATE KEY UPDATE enabled = VALUES(enabled)",
		feature, enabled)
	return err
}

// LoadSettings and SaveSetting make Flags a kernel.SettingStore.
func (f *Flags) LoadSettings(ctx context.Context) (map[string]string, error) {
	rows, err := f.s.db.QueryContext(ctx, "SELECT k, v FROM `kernel_system`.settings")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (f *Flags) SaveSetting(ctx context.Context, key, value string) error {
	if value == "" {
		_, err := f.s.db.ExecContext(ctx, "DELETE FROM `kernel_system`.settings WHERE k = ?", key)
		return err
	}
	_, err := f.s.db.ExecContext(ctx,
		"INSERT INTO `kernel_system`.settings (k, v) VALUES (?, ?) ON DUPLICATE KEY UPDATE v = VALUES(v)", key, value)
	return err
}
