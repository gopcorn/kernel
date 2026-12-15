// adapters/mariadb/isolation.go

package mariadb

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sync"

	"github.com/go-sql-driver/mysql"
)

// By default, the SQL that a feature runs through sdk.SQL runs with the
// kernel's own account, so one feature can read the tables of another. IsolateSQL
// closes that gap: each feature gets its own MariaDB user with rights on its own
// database only, and its SQL runs on its own connection as that user.
//
// The cost: the SQL of a feature is a separate transaction from the key-value
// changes of the same InTx call. It commits when the InTx call ends, just before
// the other changes, and it rolls back when the call returns an error. MariaDB
// cannot share one transaction between two users.

// isolation holds what the kernel needs to connect as a feature user.
type isolation struct {
	base *mysql.Config // the kernel's own settings: host, port, TLS, timeouts
	host string        // the host part of the feature users: "%" (any) unless SetUserHost changed it
	key  []byte        // set by DerivePasswords: passwords are derived from it and not stored

	mu    sync.Mutex
	pass  map[string]string  // feature -> password of its user
	pools map[string]*sql.DB // feature -> pool that connects as its user
}

// featureUser is the MariaDB user of a feature. It is short, because MySQL
// limits user names to 32 characters.
func featureUser(feature string) string {
	sum := sha256.Sum256([]byte("gopcorn-kernel-feature:" + feature))
	return "kf_" + hex.EncodeToString(sum[:])[:24]
}

// IsolateSQL turns on one MariaDB user for each feature. dsn is the DSN that
// opened the pool. The account in it must be able to create users and give them
// rights on the databases of the features (CREATE USER and GRANT OPTION). Call
// it before Prepare.
func (s *Storage) IsolateSQL(dsn string) error {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return fmt.Errorf("parse database dsn: %w", err)
	}
	s.iso = &isolation{base: cfg, host: "%", pass: map[string]string{}, pools: map[string]*sql.DB{}}
	return nil
}

// hostRE is what the host part of a MariaDB user may hold: a name, an address,
// a pattern with %, or an address with a netmask. It is put into SQL text, so
// nothing else is accepted.
var hostRE = regexp.MustCompile(`^[A-Za-z0-9._%:/-]{1,60}$`)

// SetUserHost limits where the feature users may connect from, for example
// "10.0.0.%" or the address of the kernel as MariaDB sees it. The default is
// "%", any host. Call it after IsolateSQL and before Prepare. A user that exists
// with another host keeps working; only users made after the call use the new one,
// so drop the old users to move them.
func (s *Storage) SetUserHost(host string) error {
	if s.iso == nil {
		return errors.New("call IsolateSQL before SetUserHost")
	}
	if !hostRE.MatchString(host) {
		return fmt.Errorf("user host %q must be a host name, an address or a pattern such as 10.0.0.%%", host)
	}
	s.iso.host = host
	return nil
}

// DerivePasswords makes the password of each feature user an HMAC of the
// secret and the feature name, so no password is stored in the database. The
// secret needs 32 bytes or more. Call it after IsolateSQL and before Prepare.
// Every kernel on the same database must use the same secret: when the secret
// changes, restart all of them. Rows that earlier versions stored in
// kernel_system.feature_users are deleted when a feature user is made.
func (s *Storage) DerivePasswords(secret []byte) error {
	if s.iso == nil {
		return errors.New("call IsolateSQL before DerivePasswords")
	}
	if len(secret) < 32 {
		return errors.New("the secret for feature passwords needs 32 bytes or more")
	}
	s.iso.key = append([]byte(nil), secret...)
	return nil
}

// derivedPassword is the password of a feature user when DerivePasswords is on:
// 64 hex characters, the same on every kernel that has the secret.
func derivedPassword(key []byte, feature string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("kernel-feature-db:" + feature))
	return hex.EncodeToString(m.Sum(nil))
}

// Close closes the pools of the feature users.
func (s *Storage) Close() error {
	if s.iso == nil {
		return nil
	}
	s.iso.mu.Lock()
	defer s.iso.mu.Unlock()
	var first error
	for _, p := range s.iso.pools {
		if err := p.Close(); err != nil && first == nil {
			first = err
		}
	}
	s.iso.pools = map[string]*sql.DB{}
	return first
}

// ensureUser makes the user of a feature, gives it rights on the database of
// the feature only, and remembers its password. With DerivePasswords the password
// comes from the secret and is stored nowhere. Without it the password is random
// and is kept in plain text in kernel_system.feature_users, which no feature user
// can read.
func (s *Storage) ensureUser(ctx context.Context, feature string) error {
	if _, err := s.db.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS kernel_system CHARACTER SET utf8mb4"); err != nil {
		return fmt.Errorf("create kernel_system: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS kernel_system.feature_users ("+
		"feature VARCHAR(64) NOT NULL PRIMARY KEY, password CHAR(64) NOT NULL)"); err != nil {
		return fmt.Errorf("create feature_users: %w", err)
	}
	var pass string
	if s.iso.key != nil {
		pass = derivedPassword(s.iso.key, feature)
	} else {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		// INSERT IGNORE: two kernels that start together keep the first password.
		if _, err := s.db.ExecContext(ctx, "INSERT IGNORE INTO kernel_system.feature_users (feature, password) VALUES (?, ?)",
			feature, hex.EncodeToString(b)); err != nil {
			return err
		}
		if err := s.db.QueryRowContext(ctx, "SELECT password FROM kernel_system.feature_users WHERE feature = ?", feature).Scan(&pass); err != nil {
			return err
		}
	}
	user, host := featureUser(feature), s.iso.host
	// user and pass are hex, host passed hostRE, and the database name was checked by checkName: no quoting problem.
	for _, q := range []string{
		fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%s' IDENTIFIED BY '%s'", user, host, pass),
		fmt.Sprintf("ALTER USER '%s'@'%s' IDENTIFIED BY '%s'", user, host, pass),
		fmt.Sprintf("GRANT SELECT, INSERT, UPDATE, DELETE, CREATE TEMPORARY TABLES ON %s.* TO '%s'@'%s'", dbOf(feature), user, host),
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("make the database user of feature %s: %w (the account of the kernel needs CREATE USER and GRANT OPTION; set KERNEL_MARIADB_SQL=shared to run feature SQL with the kernel account instead)", feature, err)
		}
	}
	if s.iso.key != nil { // the password lives in the secret now: forget what an earlier version stored
		if _, err := s.db.ExecContext(ctx, "DELETE FROM kernel_system.feature_users WHERE feature = ?", feature); err != nil {
			return err
		}
	}
	s.iso.mu.Lock()
	s.iso.pass[feature] = pass
	s.iso.mu.Unlock()
	return nil
}

// featurePool returns the pool that connects as the user of a feature.
func (s *Storage) featurePool(feature string) (*sql.DB, error) {
	iso := s.iso
	iso.mu.Lock()
	defer iso.mu.Unlock()
	if p, ok := iso.pools[feature]; ok {
		return p, nil
	}
	pass, ok := iso.pass[feature]
	if !ok {
		return nil, errors.New("the database user of this feature is not ready")
	}
	cfg := iso.base.Clone()
	cfg.User, cfg.Passwd = featureUser(feature), pass
	cfg.DBName = "kernel_" + feature
	cfg.MultiStatements = false // one statement at a time for feature SQL
	cfg.ParseTime = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	p := sql.OpenDB(connector)
	p.SetMaxOpenConns(5)
	iso.pools[feature] = p
	return p, nil
}

// sqlScope is the transaction of the feature user for one InTx call. It starts
// when the first SQL statement runs.
type sqlScope struct {
	s       *Storage
	feature string
	tx      *sql.Tx
}

func (sc *sqlScope) begin(ctx context.Context) (*sql.Tx, error) {
	if sc.tx != nil {
		return sc.tx, nil
	}
	p, err := sc.s.featurePool(sc.feature)
	if err != nil {
		return nil, err
	}
	tx, err := p.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	sc.tx = tx
	return tx, nil
}

// commit ends the SQL of the call. It does nothing when no SQL ran.
func (sc *sqlScope) commit() error {
	if sc == nil || sc.tx == nil {
		return nil
	}
	tx := sc.tx
	sc.tx = nil
	return tx.Commit()
}

// rollback undoes the SQL of the call. It does nothing after commit.
func (sc *sqlScope) rollback() {
	if sc == nil || sc.tx == nil {
		return
	}
	_ = sc.tx.Rollback()
	sc.tx = nil
}
