package queue

import (
	"context"
	"crypto/sha256"

	"github.com/jackc/pgx/v5"
)

// TakeHit counts an event of the key of a Webhook and says whether it is one of the first perHour
// of the last hour. One that is not is not counted. ref is the id of the event: a repeat of a
// counted one is taken and not counted again; empty: every event counts.
func (q *Postgres) TakeHit(ctx context.Context, ns, webhook, key, ref string, perHour int32) (taken bool, err error) {
	// The sender writes the key: its hash has a fixed size and no byte the database refuses.
	hash := sha256.Sum256([]byte(key))
	err = pgx.BeginFunc(ctx, q.db, func(tx pgx.Tx) error {
		// Two copies must not both take the last place.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"aaso-hits:"+q.schema+":"+ns+"/"+webhook); err != nil {
			return err
		}
		var (
			count    int32
			repeated bool
		)
		if err := tx.QueryRow(ctx, `SELECT count(*), coalesce(bool_or($4 <> '' AND ref = $4), false) FROM webhook_hits
			WHERE ns = $1 AND webhook = $2 AND key = $3 AND at > now() - interval '1 hour'`,
			ns, webhook, hash[:], ref).Scan(&count, &repeated); err != nil {
			return err
		}
		if taken = repeated || count < perHour; !taken || repeated {
			return nil
		}
		_, err := tx.Exec(ctx, `INSERT INTO webhook_hits (ns, webhook, key, ref) VALUES ($1, $2, $3, $4)`,
			ns, webhook, hash[:], ref)
		return err
	})
	return taken, typed(err)
}
