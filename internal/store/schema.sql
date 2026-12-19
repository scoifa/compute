CREATE TABLE principals (
 id TEXT PRIMARY KEY, role TEXT NOT NULL CHECK(role IN ('worker','submitter','reader')),
 digest BLOB NOT NULL UNIQUE, revoked INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE workers (
 id TEXT PRIMARY KEY REFERENCES principals(id), os TEXT NOT NULL, arch TEXT NOT NULL,
 slots INTEGER NOT NULL, memory INTEGER NOT NULL, available INTEGER NOT NULL, seen INTEGER NOT NULL
);
CREATE TABLE jobs (
 id TEXT PRIMARY KEY, owner TEXT NOT NULL REFERENCES principals(id),
 kind TEXT NOT NULL, width INTEGER NOT NULL, height INTEGER NOT NULL, iterations INTEGER NOT NULL, rows INTEGER NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('active','completed','failed','cancelled')),
 created INTEGER NOT NULL, dispatch INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX owner_jobs ON jobs(owner, created);
CREATE TABLE tiles (
 job TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
 start INTEGER NOT NULL, end INTEGER NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('queued','leased','running','completed','failed','cancelled')),
 worker TEXT REFERENCES workers(id), attempt TEXT UNIQUE, tries INTEGER NOT NULL DEFAULT 0,
 expires INTEGER NOT NULL DEFAULT 0, hard_until INTEGER NOT NULL DEFAULT 0, pixels BLOB,
 PRIMARY KEY(job,start)
);
CREATE INDEX tile_worker ON tiles(worker,state);
PRAGMA user_version=1;
