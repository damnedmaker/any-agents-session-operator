package queue

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

// The last migration that came before undo steps were required.
const lastWithoutUndo = "0012_context.sql"

// shape lists the columns, constraints and indexes of the schema, without its name.
func shape(t *testing.T, q *Postgres) (lines string) {
	t.Helper()
	check(t, q.db.QueryRow(t.Context(), `SELECT string_agg(line, E'\n' ORDER BY line) FROM (
		SELECT concat_ws(' ', table_name, column_name, udt_name, is_nullable, column_default) AS line
			FROM information_schema.columns WHERE table_schema = $1
		UNION ALL SELECT concat_ws(' ', conrelid::regclass, conname, pg_get_constraintdef(oid))
			FROM pg_constraint WHERE connamespace IN (SELECT oid FROM pg_namespace WHERE nspname = $1)
		UNION ALL SELECT indexdef FROM pg_indexes WHERE schemaname = $1) AS s`, q.schema).Scan(&lines))
	return strings.ReplaceAll(lines, q.schema+".", "")
}

// Every new migration goes down to the schema of before and up again over stored rows; one without
// an undo step stops the way down. A made-up last one keeps this true while there is none.
// A new migration adds rows of its own here.
func TestUndoAndUpAgain(t *testing.T) {
	q, _ := newQueue(t)
	stored := add(t, q, poolA, "kept", 1)
	record(t, q, Run{UID: "u", Namespace: "ns", Session: "s", Run: 1, Prompt: "kept"})
	before := fstest.MapFS{}
	source := fstest.MapFS{
		"migrations/9999_test.sql":      {Data: []byte(`ALTER TABLE items ADD COLUMN extra int NOT NULL DEFAULT 1`)},
		"migrations/9999_test.down.sql": {Data: []byte(`ALTER TABLE items DROP COLUMN extra`)},
	}
	files, err := fs.Glob(migrations, "migrations/*.sql")
	check(t, err)
	for _, f := range files {
		source[f] = &fstest.MapFile{Data: must(fs.ReadFile(migrations, f))(t)}
		if strings.TrimPrefix(f, "migrations/") <= lastWithoutUndo {
			before[f] = source[f]
		}
	}
	old, err := connect(t.Context(), Config{DSN: dsn, Schema: q.schema + "_before"})
	check(t, err)
	t.Cleanup(old.Close)
	check(t, old.migrate(t.Context(), before))
	last := func() (name string) {
		check(t, q.db.QueryRow(t.Context(), `SELECT max(name) FROM migrations`).Scan(&name))
		return name
	}

	check(t, q.migrate(t.Context(), source))
	up := shape(t, q)
	must(q.TakeHit(t.Context(), "ns", "hook", "key", "", 1))(t)
	check(t, q.undo(t.Context(), source, "9999_test.sql"))
	if err := q.undo(t.Context(), source, "9999_test.sql"); !errors.Is(err, ErrUndoRefused) {
		t.Fatalf("undone twice: %v", err)
	}
	for {
		err := q.undo(t.Context(), source, last())
		if errors.Is(err, ErrUndoRefused) {
			break
		}
		check(t, err)
	}
	if name := last(); name != lastWithoutUndo {
		t.Fatalf("down stopped at %s: no undo step (NNNN_name%s)", name, undoSuffix)
	}
	if got, want := shape(t, q), shape(t, old); got != want {
		t.Fatalf("schema after down:\n%s\nbefore up:\n%s", got, want)
	}

	check(t, q.migrate(t.Context(), source))
	if got := shape(t, q); got != up {
		t.Fatalf("schema up again:\n%s\nfirst time:\n%s", got, up)
	}
	if got := must(q.Get(t.Context(), stored.ID))(t); got.Prompt != "kept" || got.State != StateQueued {
		t.Fatalf("stored item: %+v", got)
	}
	if got := must(q.GetRun(t.Context(), "u", 1))(t); got.Prompt != "kept" || got.Models != nil {
		t.Fatalf("stored run: %+v", got)
	}
}
