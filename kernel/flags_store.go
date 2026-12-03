// kernel/flags_store.go

package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/gopcorn/kernel/sdk"
)

// StoreFlags is a FlagStore that keeps every flag as one JSON value in any
// sdk.Store (SQLite, MongoDB, anything that passes the store contract). Give
// it a store of its own, for example storage.StoreFor("kernel_system").
//
// Saves are serialised inside this process. Two kernels sharing one store and
// switching flags at the same instant could overwrite each other's change
// (the store contract does not promise serialisable transactions); with
// Postgres or MariaDB use their flag stores, which write one row per flag.
type StoreFlags struct {
	store sdk.Store
	mu    sync.Mutex
}

const flagsKey = "flags"

func NewStoreFlags(s sdk.Store) *StoreFlags { return &StoreFlags{store: s} }

func (f *StoreFlags) Load(ctx context.Context) (map[string]bool, error) {
	v, err := f.store.Get(ctx, flagsKey)
	if errors.Is(err, sdk.ErrNotFound) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	flags := map[string]bool{}
	if err := json.Unmarshal(v, &flags); err != nil {
		return nil, err
	}
	return flags, nil
}

// Save reads, changes and writes the map in one transaction.
func (f *StoreFlags) Save(ctx context.Context, feature string, enabled bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.store.InTx(ctx, func(tx sdk.Tx) error {
		flags := map[string]bool{}
		v, err := tx.Get(ctx, flagsKey)
		switch {
		case errors.Is(err, sdk.ErrNotFound):
		case err != nil:
			return err
		default:
			if err := json.Unmarshal(v, &flags); err != nil {
				return err
			}
		}
		flags[feature] = enabled
		out, err := json.Marshal(flags)
		if err != nil {
			return err
		}
		return tx.Put(ctx, flagsKey, out)
	})
}

const settingsKey = "settings"

func (f *StoreFlags) LoadSettings(ctx context.Context) (map[string]string, error) {
	v, err := f.store.Get(ctx, settingsKey)
	if errors.Is(err, sdk.ErrNotFound) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	return m, json.Unmarshal(v, &m)
}

func (f *StoreFlags) SaveSetting(ctx context.Context, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.store.InTx(ctx, func(tx sdk.Tx) error {
		m := map[string]string{}
		v, err := tx.Get(ctx, settingsKey)
		switch {
		case errors.Is(err, sdk.ErrNotFound):
		case err != nil:
			return err
		default:
			if err := json.Unmarshal(v, &m); err != nil {
				return err
			}
		}
		if value == "" {
			delete(m, key)
		} else {
			m[key] = value
		}
		out, err := json.Marshal(m)
		if err != nil {
			return err
		}
		return tx.Put(ctx, settingsKey, out)
	})
}
