// Package cache persists per-file scan results in SQLite, keyed by
// path + size + mtime, so a re-scan only touches files that changed.
package cache

import (
	"database/sql"
	"strconv"

	_ "modernc.org/sqlite"
)

type Entry struct {
	Path  string
	Size  int64
	MTime int64 // unix nanoseconds
	Kind  string
}

type Cache struct{ db *sql.DB }

func Open(path string) (*Cache, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS files(
		path TEXT PRIMARY KEY, size INTEGER NOT NULL, mtime INTEGER NOT NULL, kind TEXT NOT NULL)`)
	if err != nil {
		db.Close()
		return nil, err
	}
	c := &Cache{db}
	if err := c.initMetrics(); err != nil {
		db.Close()
		return nil, err
	}
	return c, nil
}

func (c *Cache) Close() error { return c.db.Close() }

// Load returns every cached entry as a map keyed by path.
func (c *Cache) Load() (map[string]Entry, error) {
	rows, err := c.db.Query(`SELECT path,size,mtime,kind FROM files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Path, &e.Size, &e.MTime, &e.Kind); err != nil {
			return nil, err
		}
		m[e.Path] = e
	}
	return m, rows.Err()
}

// Save upserts entries in one transaction.
func (c *Cache) Save(entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	st, err := tx.Prepare(`INSERT INTO files(path,size,mtime,kind) VALUES(?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET size=excluded.size,mtime=excluded.mtime,kind=excluded.kind`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer st.Close()
	for _, e := range entries {
		if _, err := st.Exec(e.Path, e.Size, e.MTime, e.Kind); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// Metrics are the per-image measurements produced by the analyze step.
type Metrics struct {
	Path   string
	Taken  int64 // EXIF capture time, unix seconds; 0 if unknown
	W, H   int
	Sharp  float64
	Hash   uint64
	Failed bool
}

func (c *Cache) initMetrics() error {
	_, err := c.db.Exec(`CREATE TABLE IF NOT EXISTS metrics(
		path TEXT PRIMARY KEY, size INTEGER NOT NULL, mtime INTEGER NOT NULL,
		taken INTEGER NOT NULL, w INTEGER NOT NULL, h INTEGER NOT NULL,
		sharp REAL NOT NULL, hash TEXT NOT NULL, failed INTEGER NOT NULL)`)
	return err
}

// Pending returns files of the given kind (under prefix) that have no
// up-to-date metrics row.
func (c *Cache) Pending(kind, prefix string) ([]Entry, error) {
	rows, err := c.db.Query(`SELECT f.path,f.size,f.mtime,f.kind FROM files f
		LEFT JOIN metrics m ON m.path=f.path AND m.size=f.size AND m.mtime=f.mtime
		WHERE f.kind=? AND substr(f.path,1,?)=? AND m.path IS NULL`, kind, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Path, &e.Size, &e.MTime, &e.Kind); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type MetricsRow struct {
	Entry
	Metrics
}

func (c *Cache) SaveMetrics(rows []MetricsRow) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	st, err := tx.Prepare(`INSERT INTO metrics(path,size,mtime,taken,w,h,sharp,hash,failed) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET size=excluded.size,mtime=excluded.mtime,taken=excluded.taken,
		w=excluded.w,h=excluded.h,sharp=excluded.sharp,hash=excluded.hash,failed=excluded.failed`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer st.Close()
	for _, r := range rows {
		f := 0
		if r.Failed {
			f = 1
		}
		// hash stored as hex text: SQLite integers are signed 64-bit.
		if _, err := st.Exec(r.Entry.Path, r.Entry.Size, r.Entry.MTime, r.Taken, r.W, r.H, r.Sharp,
			strconv.FormatUint(r.Hash, 16), f); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// MetricsUnder returns all successful metrics for paths under prefix.
func (c *Cache) MetricsUnder(prefix string) ([]Metrics, error) {
	rows, err := c.db.Query(`SELECT path,taken,w,h,sharp,hash FROM metrics
		WHERE failed=0 AND substr(path,1,?)=?`, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Metrics
	for rows.Next() {
		var m Metrics
		var h string
		if err := rows.Scan(&m.Path, &m.Taken, &m.W, &m.H, &m.Sharp, &h); err != nil {
			return nil, err
		}
		m.Hash, _ = strconv.ParseUint(h, 16, 64)
		out = append(out, m)
	}
	return out, rows.Err()
}

// Forget removes paths from both tables (used after files are moved away).
func (c *Cache) Forget(paths []string) error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	for _, p := range paths {
		if _, err := tx.Exec(`DELETE FROM metrics WHERE path=?`, p); err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`DELETE FROM files WHERE path=?`, p); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}
