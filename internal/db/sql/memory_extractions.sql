-- name: GetMemoryWatermark :one
SELECT last_message_id FROM memory_extractions WHERE session_id = ?;

-- name: SetMemoryWatermark :exec
INSERT INTO memory_extractions (session_id, last_message_id, extracted_at)
VALUES (?, ?, strftime('%s', 'now'))
ON CONFLICT (session_id) DO UPDATE SET
    last_message_id = excluded.last_message_id,
    extracted_at = excluded.extracted_at;
