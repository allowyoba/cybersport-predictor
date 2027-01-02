//go:build integration

package postgres_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	pg "cybersport-predictor/internal/adapter/postgres"
	"github.com/jackc/pgx/v5"
)

func TestPilotAuditDoesNotInferParticipationFromDelivery(t *testing.T) {
	pool, ctx, p, start := closedOddsFixture(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO ai_prediction(match_id,profile,model,first_team_id,second_team_id,first_score,second_score,series_kind,series_size,context,answer,requested_at,predicted_at)
 SELECT match_id,'test','test',first_team_id,second_team_id,2,0,'BEST_OF',3,'{}','{}',$2,$2 FROM match_poll WHERE id=$1`, p.ID.Value, start.Add(-time.Minute))
	exec(`INSERT INTO ai_poll_entry(poll_id,match_id,enrolled_at) SELECT id,match_id,$2 FROM match_poll WHERE id=$1`, p.ID.Value, start.Add(-time.Minute))
	check := func(timely bool, receipts int) {
		t.Helper()
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		var raw []byte
		if err = tx.QueryRow(ctx, pg.PilotAuditSQL).Scan(&raw); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal("unscoped report", err)
		}
		if _, err = tx.Exec(ctx, "SELECT set_config('pilot.poll_id',$1,true)", p.ID.Value.String()); err != nil {
			t.Fatal(err)
		}
		if err = tx.QueryRow(ctx, pg.PilotAuditSQL).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var result struct {
			Timely        bool `json:"ai_timely"`
			Receipts      int  `json:"result_receipts"`
			Votes, Stakes int
		}
		if err = json.Unmarshal(raw, &result); err != nil || result.Timely != timely || result.Receipts != receipts || result.Votes != 0 || result.Stakes != 0 {
			t.Fatal("pilot evidence", err)
		}
		var fields map[string]any
		if err = json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		for _, value := range fields {
			switch value.(type) {
			case bool, float64, nil:
			default:
				t.Fatal("non-aggregate data")
			}
		}
	}
	check(true, 0)
	exec(`INSERT INTO telegram_delivery_receipt(delivery_key,response,result_poll_id,result_queued_at)
 VALUES('first','{}',$1,now()),('second','{}',$1,now())`, p.ID.Value)
	check(true, 2)
	exec("UPDATE ai_poll_entry SET enrolled_at=$2 WHERE poll_id=$1", p.ID.Value, start)
	check(false, 2)
}
