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
