package store

// cacheSchemaVersion is the version recorded in the cache's meta table. The
// cache does not migrate: a cache stamped with any other version is disposable
// and rebuilt from scratch (SPEC §9.2). Version 2 adds the messages(message_id)
// index (012) so the per-message "is this Message-ID already cached" check is
// an index lookup, not a full table scan over a backfilled mailbox. Version 3
// (029) makes bodies.text NULL mean "never searched for text": an open writes
// NULL rather than the empty string, so 029's pass can tell a message whose body
// it has never extracted text from one it searched and found nothing in. A
// version-2 cache wrote the empty string on every open, so it cannot be read as
// searched-or-not and is rebuilt. Version 4 (036) adds the list-page indexes:
// folders(role), messages(folder_id, pending, thread_id) and a covering
// messages(thread_id, pending, folder_id, display date), so a 100k-mailbox page
// no longer scans the whole messages table.
const cacheSchemaVersion = 4

// cacheSchema is the whole cache.db schema in one transaction: every table,
// index, the FTS5 virtual table and the triggers that keep it in step with the
// source rows. It is applied atomically, so a failure leaves an empty file
// rather than a half-built schema.
//
// The FTS table is contentless (content=”) with contentless_delete=1: rows can
// be removed by rowid but a partial-column UPDATE is rejected, so every
// re-index is DELETE-then-INSERT. The triggers are the single write path; no
// caller touches message_fts directly.
const cacheSchema = `
CREATE TABLE meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE folders (
	id                INTEGER PRIMARY KEY,
	name              TEXT NOT NULL,
	delim             TEXT NOT NULL DEFAULT '',
	role              TEXT,
	parent_id         INTEGER REFERENCES folders(id) ON DELETE CASCADE,
	subscribed        INTEGER NOT NULL DEFAULT 0,
	uidvalidity       INTEGER NOT NULL DEFAULT 0,
	uidnext           INTEGER NOT NULL DEFAULT 0,
	highestmodseq     INTEGER NOT NULL DEFAULT 0,
	total             INTEGER NOT NULL DEFAULT 0,
	unread            INTEGER NOT NULL DEFAULT 0,
	oldest_synced_uid INTEGER NOT NULL DEFAULT 0
);

-- A plain UNIQUE(parent_id, name) would not constrain top-level folders, whose
-- parent_id is NULL; the COALESCE expression index does.
CREATE UNIQUE INDEX folders_name_parent ON folders(COALESCE(parent_id, 0), name);

CREATE TABLE threads (
	id            INTEGER PRIMARY KEY,
	key           TEXT NOT NULL UNIQUE,
	subject_norm  TEXT NOT NULL DEFAULT '',
	last_date     INTEGER NOT NULL DEFAULT 0,
	message_count INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX threads_last_date ON threads(last_date DESC);

CREATE TABLE thread_refs (
	ref_id    TEXT PRIMARY KEY,
	thread_id INTEGER NOT NULL REFERENCES threads(id) ON DELETE CASCADE
);

CREATE TABLE messages (
	id             INTEGER PRIMARY KEY,
	folder_id      INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
	uid            INTEGER NOT NULL,
	modseq         INTEGER NOT NULL DEFAULT 0,
	flags          TEXT NOT NULL DEFAULT '[]',
	keywords       TEXT NOT NULL DEFAULT '[]',
	message_id     TEXT NOT NULL DEFAULT '',
	in_reply_to    TEXT NOT NULL DEFAULT '',
	refs           TEXT NOT NULL DEFAULT '',
	thread_id      INTEGER REFERENCES threads(id) ON DELETE SET NULL,
	internal_date  INTEGER NOT NULL DEFAULT 0,
	date           INTEGER NOT NULL DEFAULT 0,
	from_name      TEXT NOT NULL DEFAULT '',
	from_addr      TEXT NOT NULL DEFAULT '',
	to_json        TEXT,
	cc_json        TEXT,
	reply_to       TEXT NOT NULL DEFAULT '',
	subject        TEXT NOT NULL DEFAULT '',
	snippet        TEXT NOT NULL DEFAULT '',
	size           INTEGER NOT NULL DEFAULT 0,
	has_attachment INTEGER NOT NULL DEFAULT 0,
	body_state     TEXT NOT NULL DEFAULT 'none',
	pending        TEXT NOT NULL DEFAULT '',
	UNIQUE (folder_id, uid)
);

CREATE INDEX messages_folder_date ON messages(folder_id, internal_date DESC);
CREATE INDEX messages_thread ON messages(thread_id);
CREATE INDEX messages_message_id ON messages(message_id);
-- List-page support (036, SPEC §15.10): a view matches by folder role, and the
-- display aggregate reads a matched thread's messages by (thread_id, pending)
-- with the date columns covered. Without these a 50-row inbox page scanned all
-- 100k messages and missed the 50 ms budget.
CREATE INDEX folders_role ON folders(role);
CREATE INDEX messages_folder_pending_thread ON messages(folder_id, pending, thread_id);
CREATE INDEX messages_thread_pending_cover ON messages(thread_id, pending, folder_id,
	COALESCE(NULLIF(date, 0), internal_date));

CREATE TABLE bodies (
	message_rowid INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
	text          TEXT,
	mime          BLOB
);

CREATE TABLE parts (
	message_rowid INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	part          TEXT NOT NULL,
	filename      TEXT NOT NULL DEFAULT '',
	content_type  TEXT NOT NULL DEFAULT '',
	size          INTEGER NOT NULL DEFAULT 0,
	content_id    TEXT NOT NULL DEFAULT '',
	inline        INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (message_rowid, part)
);

CREATE TABLE addresses (
	addr       TEXT PRIMARY KEY,
	name       TEXT NOT NULL DEFAULT '',
	sent_count INTEGER NOT NULL DEFAULT 0,
	recv_count INTEGER NOT NULL DEFAULT 0,
	last_seen  INTEGER NOT NULL DEFAULT 0
);

CREATE VIRTUAL TABLE message_fts USING fts5(
	subject, from_text, to_text, body,
	content='',
	contentless_delete=1,
	tokenize='unicode61 remove_diacritics 2'
);

-- Header indexing. from_text is name+addr; to_text is the recipients from
-- to_json, guarded with json_valid so NULL or malformed JSON cannot abort the
-- insert; body comes from the matching bodies row (empty when absent).
CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
	DELETE FROM message_fts WHERE rowid = new.id;
	INSERT INTO message_fts(rowid, subject, from_text, to_text, body)
	VALUES (
		new.id,
		COALESCE(new.subject, ''),
		COALESCE(new.from_name, '') || ' ' || COALESCE(new.from_addr, ''),
		COALESCE((SELECT group_concat(
			COALESCE(json_extract(j.value, '$.name'), '') || ' ' ||
			COALESCE(json_extract(j.value, '$.addr'), ''), ' ')
			FROM json_each(CASE WHEN json_valid(new.to_json) THEN new.to_json ELSE '[]' END) AS j), ''),
		COALESCE((SELECT text FROM bodies WHERE message_rowid = new.id), '')
	);
END;

-- Scoped to the indexed columns so a flag-only update (the poll/QRESYNC path)
-- does not re-index unchanged text.
CREATE TRIGGER messages_au AFTER UPDATE OF subject, from_name, from_addr, to_json ON messages BEGIN
	DELETE FROM message_fts WHERE rowid = new.id;
	INSERT INTO message_fts(rowid, subject, from_text, to_text, body)
	VALUES (
		new.id,
		COALESCE(new.subject, ''),
		COALESCE(new.from_name, '') || ' ' || COALESCE(new.from_addr, ''),
		COALESCE((SELECT group_concat(
			COALESCE(json_extract(j.value, '$.name'), '') || ' ' ||
			COALESCE(json_extract(j.value, '$.addr'), ''), ' ')
			FROM json_each(CASE WHEN json_valid(new.to_json) THEN new.to_json ELSE '[]' END) AS j), ''),
		COALESCE((SELECT text FROM bodies WHERE message_rowid = new.id), '')
	);
END;

CREATE TRIGGER messages_ad AFTER DELETE ON messages BEGIN
	DELETE FROM message_fts WHERE rowid = old.id;
END;

-- Body text changes re-index the message with its header terms intact.
CREATE TRIGGER bodies_ai AFTER INSERT ON bodies BEGIN
	DELETE FROM message_fts WHERE rowid = new.message_rowid;
	INSERT INTO message_fts(rowid, subject, from_text, to_text, body)
	SELECT m.id,
		COALESCE(m.subject, ''),
		COALESCE(m.from_name, '') || ' ' || COALESCE(m.from_addr, ''),
		COALESCE((SELECT group_concat(
			COALESCE(json_extract(j.value, '$.name'), '') || ' ' ||
			COALESCE(json_extract(j.value, '$.addr'), ''), ' ')
			FROM json_each(CASE WHEN json_valid(m.to_json) THEN m.to_json ELSE '[]' END) AS j), ''),
		COALESCE(new.text, '')
	FROM messages m WHERE m.id = new.message_rowid;
END;

CREATE TRIGGER bodies_au AFTER UPDATE ON bodies BEGIN
	DELETE FROM message_fts WHERE rowid = old.message_rowid;
	INSERT INTO message_fts(rowid, subject, from_text, to_text, body)
	SELECT m.id,
		COALESCE(m.subject, ''),
		COALESCE(m.from_name, '') || ' ' || COALESCE(m.from_addr, ''),
		COALESCE((SELECT group_concat(
			COALESCE(json_extract(j.value, '$.name'), '') || ' ' ||
			COALESCE(json_extract(j.value, '$.addr'), ''), ' ')
			FROM json_each(CASE WHEN json_valid(m.to_json) THEN m.to_json ELSE '[]' END) AS j), ''),
		COALESCE(new.text, '')
	FROM messages m WHERE m.id = old.message_rowid;
END;

-- Removing a body keeps the header terms (body becomes empty).
CREATE TRIGGER bodies_ad AFTER DELETE ON bodies BEGIN
	DELETE FROM message_fts WHERE rowid = old.message_rowid;
	INSERT INTO message_fts(rowid, subject, from_text, to_text, body)
	SELECT m.id,
		COALESCE(m.subject, ''),
		COALESCE(m.from_name, '') || ' ' || COALESCE(m.from_addr, ''),
		COALESCE((SELECT group_concat(
			COALESCE(json_extract(j.value, '$.name'), '') || ' ' ||
			COALESCE(json_extract(j.value, '$.addr'), ''), ' ')
			FROM json_each(CASE WHEN json_valid(m.to_json) THEN m.to_json ELSE '[]' END) AS j), ''),
		''
	FROM messages m WHERE m.id = old.message_rowid;
END;
`

// cacheRequiredObjects lists the tables, indices and triggers a healthy cache
// must have. It is a function, not a package variable, so the linter against
// globals holds. A cache missing any of them is rebuilt.
func cacheRequiredObjects() []string {
	return []string{
		"meta", "folders", "threads", "thread_refs", "messages", "bodies", "parts", "addresses",
		"message_fts",
		"folders_name_parent", "threads_last_date", "messages_folder_date", "messages_thread",
		"messages_message_id", "folders_role", "messages_folder_pending_thread",
		"messages_thread_pending_cover",
		"messages_ai", "messages_au", "messages_ad",
		"bodies_ai", "bodies_au", "bodies_ad",
	}
}
