package db

import "database/sql"

// SQL returns the shared, size-capped connection pool for raw queries.
func (db *DB) SQL() (*sql.DB, error) {
	return db.conn.DB()
}
