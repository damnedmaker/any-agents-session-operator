package queue

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// The last migration that came before undo steps were required.
const lastWithoutUndo = "0012_context.sql"

func missingUndo(t *testing.T, source fs.FS) (missing []string) {
	t.Helper()
	files, err := fs.Glob(source, "migrations/*.sql")
	check(t, err)
	for _, f := range files {
		name := strings.TrimPrefix(f, "migrations/")
		if strings.HasSuffix(name, undoSuffix) || name <= lastWithoutUndo {
			continue
		}
		sql, err := fs.ReadFile(source, strings.TrimSuffix(f, ".sql")+undoSuffix)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(sql)) == "" {
			missing = append(missing, name)
		}
	}
	return missing
}

func TestEveryNewMigrationHasUndo(t *testing.T) {
	if m := missingUndo(t, migrations); m != nil {
		t.Errorf("add an undo step (NNNN_name%s) for %v", undoSuffix, m)
	}
	without := fstest.MapFS{"migrations/0001_old.sql": {}, "migrations/9999_new.sql": {}}
	if m := missingUndo(t, without); !slices.Equal(m, []string{"9999_new.sql"}) {
		t.Errorf("a new migration without an undo step: %v", m)
	}
}

// Every migration that has an undo step goes down and up again over stored rows. A made-up last
// one keeps this true while there is none.
func TestUndoAndUpAgain(t *testing.T) {
	q, _ := newQueue(t)
	stored := add(t, q, poolA, "kept", 1)
	source := fstest.MapFS{
		"migrations/9999_test.sql":      {Data: []byte(`ALTER TABLE items ADD COLUMN extra int NOT NULL DEFAULT 1`)},
		"migrations/9999_test.down.sql": {Data: []byte(`ALTER TABLE items DROP COLUMN extra`)},
	}
	files, err := fs.Glob(migrations, "migrations/*.sql")
	check(t, err)
	for _, f := range files {
		source[f] = &fstest.MapFile{Data: must(fs.ReadFile(migrations, f))(t)}
	}
	extra := func() (n int) {
		check(t, q.db.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = $1 AND table_name = 'items' AND column_name = 'extra'`, q.schema).Scan(&n))
		return n
	}
	kept := func() {
		t.Helper()
		if got := must(q.Get(t.Context(), stored.ID))(t); got.Prompt != "kept" || got.State != StateQueued {
			t.Fatalf("stored item: %+v", got)
		}
	}

	check(t, q.migrate(t.Context(), source))
	var undone []string
	for {
		name, err := q.undo(t.Context(), source)
		if errors.Is(err, ErrNoUndo) {
			break
		}
		check(t, err)
		undone = append(undone, name)
	}
	if len(undone) == 0 || undone[0] != "9999_test.sql" || extra() != 0 {
		t.Fatalf("undone %v, column left: %d", undone, extra())
	}
	var last string
	check(t, q.db.QueryRow(t.Context(), `SELECT max(name) FROM migrations`).Scan(&last))
	if last != lastWithoutUndo {
		t.Fatalf("down stopped at %s", last)
	}

	check(t, q.migrate(t.Context(), source))
	if extra() != 1 {
		t.Fatal("not up again")
	}
	kept()
}
