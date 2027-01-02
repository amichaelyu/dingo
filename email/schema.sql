CREATE TABLE IF NOT EXISTS mail (
  id TEXT PRIMARY KEY,
  received INTEGER NOT NULL, -- milliseconds since 1970
  mail TEXT NOT NULL -- what Dingo gets, as JSON
);
CREATE INDEX IF NOT EXISTS mail_received ON mail (received);
