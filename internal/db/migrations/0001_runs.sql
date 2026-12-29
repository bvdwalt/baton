-- The Python version of this tool already made these tables in an existing history.
CREATE TABLE IF NOT EXISTS runs (
    id INTEGER PRIMARY KEY,
    started TEXT,
    key TEXT,
    command TEXT,
    label TEXT,
    repo TEXT,
    branch TEXT,
    sha TEXT,
    dirty INTEGER,
    waited REAL,
    seconds REAL,
    test_seconds REAL,
    cpu REAL,
    load REAL,
    exit_code INTEGER,
    interrupted INTEGER,
    projects INTEGER,
    compiled INTEGER,
    power TEXT,
    power_end TEXT
);

CREATE TABLE IF NOT EXISTS targets (run_id INTEGER, name TEXT, ms INTEGER, calls INTEGER);

CREATE TABLE IF NOT EXISTS labels (repo TEXT PRIMARY KEY, label TEXT);
