-- The MCP gateway's database. Each row is an EgressPolicy as YAML or JSON, under its metadata.name.
CREATE TABLE IF NOT EXISTS egress_policies (
  name TEXT PRIMARY KEY,
  document TEXT NOT NULL
) STRICT, WITHOUT ROWID;
