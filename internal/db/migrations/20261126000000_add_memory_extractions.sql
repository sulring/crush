-- +goose Up
-- +goose StatementBegin
-- memory_extractions records, per session, the last message automatic
-- memory extraction has read, so the next pass starts after it.
CREATE TABLE IF NOT EXISTS memory_extractions (
    session_id TEXT PRIMARY KEY,
    last_message_id TEXT NOT NULL,
    extracted_at INTEGER NOT NULL,
    FOREIGN KEY (session_id) REFERENCES sessions (id) ON DELETE CASCADE
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS memory_extractions;
-- +goose StatementEnd
