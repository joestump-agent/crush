-- name: CreateSession :one
INSERT INTO sessions (
    id,
    parent_session_id,
    title,
    message_count,
    prompt_tokens,
    completion_tokens,
    cost,
    summary_message_id,
    updated_at,
    created_at
) VALUES (
    ?,
    ?,
    ?,
    ?,
    ?,
    ?,
    ?,
    null,
    strftime('%s', 'now'),
    strftime('%s', 'now')
) RETURNING *;

-- name: GetSessionByID :one
SELECT *
FROM sessions
WHERE id = ? LIMIT 1;

-- name: GetLastSession :one
SELECT *
FROM sessions
WHERE parent_session_id IS NULL
ORDER BY updated_at DESC
LIMIT 1;

-- name: ListSessions :many
SELECT *
FROM sessions
WHERE parent_session_id is NULL
ORDER BY updated_at DESC;

-- name: ListChildSessions :many
SELECT *
FROM sessions
WHERE parent_session_id = ?
ORDER BY created_at ASC, rowid ASC;

-- name: ListAllChildSessions :many
SELECT *
FROM sessions
WHERE parent_session_id IS NOT NULL
ORDER BY parent_session_id, created_at, rowid;

-- name: UpdateSession :one
-- channel is deliberately not written here: SetSessionChannel owns the
-- binding, so a load-modify-Save cycle with a stale session cannot
-- clobber the channel the coordinator just set.
UPDATE sessions
SET
    title = ?,
    prompt_tokens = ?,
    completion_tokens = ?,
    summary_message_id = ?,
    cost = ?,
    todos = ?
WHERE id = ?
RETURNING *;

-- name: SetSessionChannel :one
UPDATE sessions
SET channel = ?
WHERE id = ?
RETURNING *;

-- name: UpdateSessionTitleAndUsage :exec
UPDATE sessions
SET
    title = ?,
    prompt_tokens = prompt_tokens + ?,
    completion_tokens = completion_tokens + ?,
    cost = cost + ?,
    updated_at = strftime('%s', 'now')
WHERE id = ?;


-- name: AddSessionCost :exec
UPDATE sessions
SET
    cost = cost + ?
WHERE id = ?;

-- name: AddSessionUsage :exec
UPDATE sessions
SET
    prompt_tokens = prompt_tokens + ?,
    completion_tokens = completion_tokens + ?,
    cost = cost + ?
WHERE id = ?;

-- name: RenameSession :exec
UPDATE sessions
SET
    title = ?
WHERE id = ?;

-- name: DeleteSession :exec
DELETE FROM sessions
WHERE id = ?;

-- name: ListDescendantSessionIDs :many
-- Returns the IDs of every session below the given one (sub-agent and
-- title sessions, and their own children), excluding the session itself.
WITH RECURSIVE descendants(id) AS (
    SELECT s.id
    FROM sessions s
    WHERE s.parent_session_id = ?
    UNION
    SELECT c.id
    FROM sessions c
    INNER JOIN descendants d ON c.parent_session_id = d.id
)
SELECT id FROM descendants;
