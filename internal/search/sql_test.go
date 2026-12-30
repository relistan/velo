package search_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/hexops/autogold/v2"
	_ "modernc.org/sqlite"

	"velo/internal/search"
	"velo/internal/search/searchtest"
)

// sqlCases is the query set whose SQL translation is golden-pinned. It covers
// every operator and the hazardous combinations (plan §5): negation of each leaf
// kind, OR across text/header/group, scope union, hostile text.
func sqlCases() map[string]string {
	return map[string]string{
		"text":           "hello",
		"phrase":         `"exact phrase"`,
		"headers":        "from:ann to:bob cc:carol subject:report",
		"bcc":            "bcc:dave",
		"has_attachment": "has:attachment",
		"filename":       "filename:pdf",
		"flag_unread":    "is:unread",
		"flag_read":      "is:read",
		"flag_starred":   "is:starred",
		"in_inbox":       "in:inbox",
		"in_anywhere":    "in:anywhere",
		"in_union":       "in:inbox in:sent hi",
		"label":          `label:"My Folder"`,
		"before":         "before:2026/01/02",
		"after":          "after:2026/01/02",
		"older_than":     "older_than:7d",
		"newer_than":     "newer_than:2m",
		"larger":         "larger:5M",
		"smaller":        "smaller:200K",
		"rfc822msgid":    "rfc822msgid:abc@x",
		"or_text":        "a OR b",
		"or_group":       "a b OR c",
		"neg_text":       "-hello",
		"neg_header":     "-subject:x",
		"neg_group":      "-(has:attachment OR from:ann)",
		"neg_scope":      "-in:inbox hi",
		"hostile":        `"; DROP TABLE messages; --`,
		"hostile_ops":    `NEEDLE "'; * AND NEAR origin:`,
		"empty":          "",
		"fallback":       "before:yesterday",
	}
}

// TestSQLGoldens pins the SQL text and argument list for every operator and
// hazard case. The '?' count must equal the argument count on every case (plan
// §3, §5). Regenerate with `go test ./internal/search -update` and review the
// diff (TESTING §6.2).
func TestSQLGoldens(t *testing.T) {
	t.Parallel()

	for name, in := range sqlCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clause := search.Parse(in, fixedOptions()).SQL()

			if got, want := strings.Count(clause.SQL, "?"), len(clause.Args); got != want {
				t.Fatalf("%q: %d placeholders but %d args", in, got, want)
			}

			autogold.ExpectFile(t, autogold.Raw(clause.String()),
				autogold.Dir(searchtest.GoldensDir()), autogold.Name(name))
		})
	}
}

// TestSQLWithHitsGoldens pins the combined server-and-cache predicate.
func TestSQLWithHitsGoldens(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"hits_text":       "hello",
		"hits_local":      "has:attachment is:unread hello",
		"hits_negated":    "-hello",
		"hits_scope":      "in:inbox hello",
		"hits_or_headers": "from:ann OR hello",
	}

	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clause := search.Parse(in, fixedOptions()).SQLWithHits([]int64{3, 7})

			if got, want := strings.Count(clause.SQL, "?"), len(clause.Args); got != want {
				t.Fatalf("%q: %d placeholders but %d args", in, got, want)
			}

			autogold.ExpectFile(t, autogold.Raw(clause.String()),
				autogold.Dir(searchtest.GoldensDir()), autogold.Name(name))
		})
	}
}

// TestSQLWithHitsRows runs the combined predicate. Row 1 is read, has an
// attachment and stored body text; row 2 is unread with neither.
func TestSQLWithHitsRows(t *testing.T) {
	t.Parallel()

	db := openCacheShape(t)
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.Exec(`INSERT INTO bodies(message_rowid, text) VALUES (1, 'hello body')`); err != nil {
		t.Fatalf("seed body: %v", err)
	}

	cases := []struct {
		name  string
		query string
		hits  []int64
		want  []int64
	}{
		{"server hit joins local match", "résumé", []int64{2}, []int64{1, 2}},
		{"empty answer keeps local matches", "résumé", nil, []int64{1}},
		{"attachment narrows hits", "has:attachment zebra", []int64{1, 2}, []int64{1}},
		{"flag narrows hits", "is:unread zebra", []int64{1, 2}, []int64{2}},
		{"scope narrows hits", "zebra", []int64{2, 3}, []int64{2}},
		{"negated word matches nothing the server did not", "-zebra", nil, nil},
		{"negation takes server hits", "-zebra", []int64{2}, []int64{2}},
		{"negation still excludes text matches", "-hello", nil, nil},
		{"double negation needs no text", "--second", nil, []int64{2}},
		{"negated header needs no text", "-subject:second", nil, []int64{1}},
		{"negation under or keeps the other side", "from:carol OR -zebra", nil, []int64{2}},
		{"negated group spares a header mismatch", "-(from:carol zebra)", nil, []int64{1}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clause := search.Parse(tc.query, fixedOptions()).SQLWithHits(tc.hits)

			if got := matchedIDs(t, db, clause); !slices.Equal(got, tc.want) {
				t.Errorf("%q with hits %v matched %v, want %v", tc.query, tc.hits, got, tc.want)
			}
		})
	}
}

// matchedIDs returns the message ids a clause matches, in order.
func matchedIDs(t *testing.T, db *sql.DB, clause search.Clause) []int64 {
	t.Helper()

	rows, err := db.Query(`SELECT m.id FROM messages m JOIN folders f ON f.id = m.folder_id WHERE `+
		clause.SQL+` ORDER BY m.id`, clause.Args...)
	if err != nil {
		t.Fatalf("query: %v\nSQL: %s", err, clause.SQL)
	}

	defer func() { _ = rows.Close() }()

	var ids []int64

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan: %v", err)
		}

		ids = append(ids, id)
	}

	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}

	return ids
}

// TestSQLScope pins the default scope and its lifting: junk and trash are
// excluded by default, in:anywhere lifts it, and a positive in:spam/in:trash
// also lifts it so the per-row folder test can reach those folders (plan §2,
// §5).
func TestSQLScope(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string // a fragment the clause must contain, or "" for absent
		not  string // a fragment the clause must not contain
	}{
		{"default excludes junk", "hello", "f.role NOT IN ('junk', 'trash')", ""},
		{"anywhere lifts", "in:anywhere hello", "", "f.role NOT IN"},
		{"spam lifts", "in:spam", "", "f.role NOT IN"},
		{"trash lifts", "in:trash", "", "f.role NOT IN"},
		{"union scope", "in:inbox in:sent", "f.role = ? OR f.role = ?", "f.role NOT IN"},
		{"negated scope does not lift", "-in:spam hello", "f.role NOT IN ('junk', 'trash')", ""},
		{"double negation lifts", "--in:spam hello", "", "f.role NOT IN"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sql := search.Parse(tc.in, fixedOptions()).SQL().SQL
			if tc.want != "" && !strings.Contains(sql, tc.want) {
				t.Errorf("%q: clause %q missing %q", tc.in, sql, tc.want)
			}

			if tc.not != "" && strings.Contains(sql, tc.not) {
				t.Errorf("%q: clause %q unexpectedly contains %q", tc.in, sql, tc.not)
			}
		})
	}
}

// TestSQLScopeLiftIsOrderIndependent pins review B1: the junk/trash lift is a
// tree property, so the same logical query must compile with (or without) the
// default filter whichever order its top-level conjuncts are written in, and
// must match the same rows. Previously a non-scope sibling written before a
// positive scope disabled the lift, so one ordering saw spam and the other did
// not. Conjunct order in the SQL text may differ; the settled facts may not.
func TestSQLScopeLiftIsOrderIndependent(t *testing.T) {
	t.Parallel()

	pairs := [][2]string{
		{"-filename:pdf (in:spam OR hello)", "(in:spam OR hello) -filename:pdf"},
		{"-from:ann (in:anywhere OR hello)", "(in:anywhere OR hello) -from:ann"},
		{"-from:ann in:spam hello", "in:spam hello -from:ann"},
		{"-is:unread in:trash hello", "in:trash -is:unread hello"},
	}

	// The fixture has a spam row whose body matches the text term, so a wrongly
	// applied default filter hides it (the exact B1 symptom: 0 rows vs 1 row).
	db := openCacheShape(t)
	t.Cleanup(func() { _ = db.Close() })

	for _, pair := range pairs {
		t.Run(pair[0], func(t *testing.T) {
			t.Parallel()

			clauses := [2]search.Clause{
				search.Parse(pair[0], fixedOptions()).SQL(),
				search.Parse(pair[1], fixedOptions()).SQL(),
			}

			filtered := [2]bool{
				strings.Contains(clauses[0].SQL, "f.role NOT IN"),
				strings.Contains(clauses[1].SQL, "f.role NOT IN"),
			}
			if filtered[0] != filtered[1] {
				t.Errorf("order changed the default filter:\n  %s\n  %s", clauses[0].SQL, clauses[1].SQL)
			}

			if filtered[0] {
				t.Errorf("positive scope did not lift the default filter: %s", clauses[0].SQL)
			}

			rows := [2]int{countRows(t, db, clauses[0]), countRows(t, db, clauses[1])}
			if rows[0] != rows[1] {
				t.Errorf("order changed the row count: %d vs %d", rows[0], rows[1])
			}

			if rows[0] == 0 {
				t.Errorf("%q matched no rows; the junk lift is still misplaced", pair[0])
			}
		})
	}
}

// TestSQLInjectionSafety proves user text only ever appears as a bound argument:
// no fragment of a hostile query reaches the statement text (plan §3, §5).
func TestSQLInjectionSafety(t *testing.T) {
	t.Parallel()

	hostile := []string{
		`"`, `*`, `NEEDLE`, `'; DROP TABLE messages; --`,
		`from:"x" OR 1=1`, `a:b`, `-hello`, `AND`, `NEAR(a b)`,
	}

	for _, in := range hostile {
		t.Run(in, func(t *testing.T) {
			t.Parallel()

			clause := search.Parse(in, fixedOptions()).SQL()
			lower := strings.ToLower(clause.SQL)

			for _, bad := range []string{"drop", "needle", "1=1 or", "near("} {
				if strings.Contains(lower, bad) {
					t.Errorf("query %q leaked %q into SQL: %s", in, bad, clause.SQL)
				}
			}

			// The user's words must appear only in the bound arguments.
			if strings.ContainsAny(in, "'") {
				if strings.Contains(clause.SQL, "';") {
					t.Errorf("query %q leaked a quote into SQL: %s", in, clause.SQL)
				}
			}
		})
	}
}

// TestSQLBoundArgsOnly asserts each hostile user value lands in Args, quoted as
// an FTS phrase, never in the statement text.
func TestSQLBoundArgsOnly(t *testing.T) {
	t.Parallel()

	clause := search.Parse(`NEEDLE "'; DROP TABLE x; --"`, fixedOptions()).SQL()
	if len(clause.Args) != 2 {
		t.Fatalf("args = %v, want two", clause.Args)
	}

	for _, arg := range clause.Args {
		s, ok := arg.(string)
		if !ok {
			t.Fatalf("arg %v is not a string", arg)
		}

		if !strings.HasPrefix(s, `"`) || !strings.HasSuffix(s, `"`) {
			t.Errorf("arg %q is not a quoted FTS phrase", s)
		}
	}
}

// TestSQLRunsAgainstCacheSchema executes every SQL golden clause against a
// cache-shaped in-process SQLite database (TESTING §2.1 permits real SQLite).
// A golden-only test cannot catch a predicate naming a column the schema lacks;
// this closes that gap (plan review note 4, note 6). It also proves the bound
// phrases are kind to FTS5, including the hostile ones.
func TestSQLRunsAgainstCacheSchema(t *testing.T) {
	t.Parallel()

	db := openCacheShape(t)
	t.Cleanup(func() { _ = db.Close() })

	for name, in := range sqlCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clause := search.Parse(in, fixedOptions()).SQL()

			q := `SELECT count(*) FROM messages m JOIN folders f ON f.id = m.folder_id WHERE ` +
				clause.SQL
			var n int
			if err := db.QueryRow(q, clause.Args...).Scan(&n); err != nil {
				t.Fatalf("query %q: %v\nSQL: %s\nargs: %v", in, err, clause.SQL, clause.Args)
			}
		})
	}
}

// TestSQLMatchesRows asserts the compiled predicates select the rows the query
// means, not merely that they execute (review non-blocking 3): the wrong column,
// a phrase treated as an AND, or a lost diacritic fold would all pass a
// count-only smoke test. Each case names its expected count on the fixture.
func TestSQLMatchesRows(t *testing.T) {
	t.Parallel()

	db := openCacheShape(t)
	t.Cleanup(func() { _ = db.Close() })

	cases := []struct {
		name string
		in   string
		want int
	}{
		{"from matches one sender", "from:ann", 1},
		{"from matches none", "from:nobody", 0},
		{"subject diacritic folds", "subject:résumé", 1},
		{"subject folds to plain", "subject:resume", 1},
		{"phrase stays adjacent", `"hello body"`, 1},
		{"phrase words split match none", `"body hello"`, 0},
		{"is:unread excludes seen", "is:unread hello", 1},
		{"is:read finds the seen one", "is:read", 1},
		{"is:starred matches none", "is:starred", 0},
		{"in:inbox narrows", "in:inbox hello", 1},
		{"default scope hides junk and trash", "hello", 2},
		{"in:anywhere lifts the scope", "in:anywhere hello", 4},
		{"has:attachment", "has:attachment", 1},
		{"filename substring is case-insensitive", "filename:PDF", 1},
		{"larger keeps the tighter bound", "larger:1M larger:2M", 1},
		{"smaller keeps the tighter bound", "smaller:1M smaller:200", 1},
		{"before boundary is exclusive", "before:2026/01/02", 1},
		{"after boundary is inclusive", "after:2026/01/01", 2},
		{"two in: terms union", "in:spam in:inbox hello", 2},
		{"bcc is never cached", "bcc:dave", 0},
		{"rfc822msgid matches bare id", "rfc822msgid:abc@x", 1},
		// Negated role scopes must include role-less folders (review B3):
		// folders.role is NULL for every custom folder, so a bare `f.role = ?`
		// under NOT would drop msg2 (the Work folder) silently.
		{"negated role keeps role-less mail", "-in:inbox hello", 1},
		{"negated role with anywhere keeps role-less mail", "in:anywhere -in:inbox hello", 3},
		{"negated trash keeps role-less mail", "in:anywhere -in:trash hello", 3},
		{"negated inbox or sent group keeps role-less mail", "in:anywhere -(in:inbox OR in:sent) hello", 3},
		{"negated sent keeps role-less mail", "-in:sent hello", 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := countRows(t, db, search.Parse(tc.in, fixedOptions()).SQL()); got != tc.want {
				t.Errorf("%q matched %d rows, want %d", tc.in, got, tc.want)
			}
		})
	}
}

// countRows runs one compiled clause against the fixture and returns the row
// count.
func countRows(t *testing.T, db *sql.DB, clause search.Clause) int {
	t.Helper()

	q := `SELECT count(*) FROM messages m JOIN folders f ON f.id = m.folder_id WHERE ` +
		clause.SQL

	var n int
	if err := db.QueryRow(q, clause.Args...).Scan(&n); err != nil {
		t.Fatalf("query: %v\nSQL: %s\nargs: %v", err, clause.SQL, clause.Args)
	}

	return n
}

// openCacheShape builds the cache columns this package's SQL references, and
// inserts a couple of rows so the subqueries execute against real data.
func openCacheShape(t *testing.T) *sql.DB {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}

	// A single connection keeps the in-memory database visible to every query.
	db.SetMaxOpenConns(1)

	schema := `
CREATE TABLE folders (
	id INTEGER PRIMARY KEY, name TEXT NOT NULL, role TEXT
);
CREATE TABLE messages (
	id INTEGER PRIMARY KEY, folder_id INTEGER NOT NULL REFERENCES folders(id),
	flags TEXT NOT NULL DEFAULT '[]', cc_json TEXT, message_id TEXT NOT NULL DEFAULT '',
	size INTEGER NOT NULL DEFAULT 0, has_attachment INTEGER NOT NULL DEFAULT 0,
	date INTEGER NOT NULL DEFAULT 0, internal_date INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE bodies (
	message_rowid INTEGER PRIMARY KEY, text TEXT
);
CREATE TABLE parts (
	message_rowid INTEGER NOT NULL, part TEXT NOT NULL, filename TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (message_rowid, part)
);
CREATE VIRTUAL TABLE message_fts USING fts5(
	subject, from_text, to_text, body, content='', contentless_delete=1,
	tokenize='unicode61 remove_diacritics 2'
);
INSERT INTO folders(id, name, role) VALUES
	(1, 'Inbox', 'inbox'), (2, 'Work', NULL), (3, 'Spam', 'junk'), (4, 'Trash', 'trash');
INSERT INTO messages(id, folder_id, flags, cc_json, message_id, size, has_attachment, date, internal_date)
VALUES
	(1, 1, '["\\Seen"]', '[{"name":"Carol","addr":"carol@x"}]', 'abc@x', 3000000, 1,
		strftime('%s', '2026-01-01 12:00:00'), 0),
	(2, 2, '[]', NULL, '', 100, 0, 0, strftime('%s', '2026-01-10 12:00:00')),
	(3, 3, '[]', NULL, '', 400, 0, strftime('%s', '2026-01-20 12:00:00'), 0),
	(4, 4, '["\\Seen"]', NULL, '', 500, 0, strftime('%s', '2026-01-25 12:00:00'), 0);
INSERT INTO parts(message_rowid, part, filename) VALUES (1, '1.2', 'Report.pdf');
INSERT INTO message_fts(rowid, subject, from_text, to_text, body) VALUES
	(1, 'résumé report', 'ann <ann@x>', 'bob <bob@x>', 'hello body'),
	(2, 'second', 'carol <carol@x>', '', 'hello again'),
	(3, 'spam stuff', 'eve <eve@x>', '', 'hello spam'),
	(4, 'junk drawer', 'frank <frank@x>', '', 'hello trash');
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	return db
}
