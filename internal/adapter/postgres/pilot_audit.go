package postgres

// PilotAuditSQL uses the live ranking filters but checks returns against the score independently.
// The session selects one poll. Neither individual votes nor forecasts leave the database.
const PilotAuditSQL = `WITH target AS (
 SELECT p.id,p.chat_id,p.match_id,p.telegram_message_id,p.telegram_poll_id,p.published_at,
 p.status='CLOSED' closed,p.bot_managed_deadline managed,p.points_mode='series' AND ((m.series_kind='BEST_OF' AND m.series_size IN (1,3,5))
 OR (m.series_kind='FIXED_MAPS' AND m.series_size=2)) AND op.mode='INSTANT' AND op.state='READY' dual,
 LEAST(p.closes_at,m.actual_started_at) cutoff,
 m.status='FINISHED' AND ` + comparisonOrder + `<>0 AND EXISTS(
 SELECT FROM poll_option o WHERE o.poll_id=p.id AND
 (o.first_score,o.second_score)=(CASE WHEN ` + comparisonOrder + `=1 THEN m.first_score ELSE m.second_score END,
 CASE WHEN ` + comparisonOrder + `=1 THEN m.second_score ELSE m.first_score END)) final,
 CASE WHEN ` + comparisonOrder + `=1 THEN m.first_score ELSE m.second_score END home,
 CASE WHEN ` + comparisonOrder + `=1 THEN m.second_score ELSE m.first_score END away,
 m.series_kind,m.series_size,ms.revision,ms.needs_vote_recount,
 os.bookmaker LIKE 'internal:%' AND os.fixture_id=m.id::text AND os.format_kind=m.series_kind
 AND os.format_size=m.series_size AND os.trained_before<=os.observed_at AND os.observed_at<=p.published_at
 AND ` + completePricedOptions + ` AS frozen
 FROM match_poll p JOIN esport_match m ON m.id=p.match_id
 LEFT JOIN match_team t1 ON t1.match_id=m.id AND t1.position=1
 LEFT JOIN match_team t2 ON t2.match_id=m.id AND t2.position=2
 LEFT JOIN poll_odds_policy op ON op.poll_id=p.id LEFT JOIN poll_odds_snapshot os ON os.poll_id=p.id
 LEFT JOIN match_settlement ms ON ms.poll_id=p.id
 WHERE p.id=nullif(current_setting('pilot.poll_id',true),'')::uuid
), ranked AS (
 ` + pricedVotes + ` AND p.id=(SELECT id FROM target))
 SELECT user_id,CASE WHEN exact THEN price_cents::bigint*10 ELSE 0 END-1000 AS profit FROM priced
), latest AS (
 SELECT DISTINCT ON (r.user_id) r.user_id,r.option_index,r.recorded_at
 FROM target t JOIN prediction_vote_revision r ON r.poll_id=t.id AND r.recorded_at<t.cutoff
 ORDER BY r.user_id,r.revision_id DESC
), stored AS (
 SELECT v.user_id,v.option_index,v.voted_at,a.points,a.kind,r.profit,
 CASE WHEN (o.first_score,o.second_score)=(t.home,t.away) THEN q.price_cents::bigint*10 ELSE 0 END-1000 expected_profit,
 CASE WHEN (o.first_score,o.second_score)=(t.home,t.away) THEN
     CASE WHEN t.series_kind='BEST_OF' AND t.series_size=1 THEN 2 ELSE t.series_size END
 WHEN sign(o.first_score-o.second_score)=sign(t.home-t.away) AND t.series_kind='BEST_OF'
     THEN t.series_size-2*abs(o.first_score+o.second_score-t.home-t.away) END expected_points,
 CASE WHEN (o.first_score,o.second_score)=(t.home,t.away) THEN 'EXACT_SCORE'
 WHEN sign(o.first_score-o.second_score)=sign(t.home-t.away) THEN 'OUTCOME' END expected_kind
 FROM target t JOIN prediction_vote v ON v.poll_id=t.id
 JOIN poll_option o ON o.poll_id=t.id AND o.option_index=v.option_index
 LEFT JOIN poll_option_odds q ON q.poll_id=t.id AND q.option_index=v.option_index
 LEFT JOIN score_award a ON a.poll_id=t.id AND a.user_id=v.user_id
 LEFT JOIN ranked r ON r.user_id=v.user_id
), receipts AS (
 SELECT d.delivery_key FROM target t JOIN telegram_delivery_receipt d ON d.result_poll_id=t.id
 UNION
 SELECT d.delivery_key FROM target t JOIN outbox_event o ON o.aggregate_id=t.id::text
 JOIN telegram_delivery_receipt d ON d.delivery_key=o.id::text
 WHERE o.aggregate_type='MATCH_POLL' AND o.event_type='telegram.match-result'
 AND o.payload->>'chatId'=t.chat_id::text AND o.payload->>'replyToMessageId'=t.telegram_message_id::text
)
SELECT json_build_object(
 'published',coalesce(t.telegram_message_id>0 AND t.telegram_poll_id<>'' AND t.published_at<t.cutoff,false),
 'closed',t.closed,'series_instant',coalesce(t.dual,false),'frozen_line',coalesce(t.frozen,false),
 'settled_revision',t.revision,'final',coalesce(t.final,false),
 'pending',coalesce(t.needs_vote_recount,false) OR EXISTS(SELECT FROM pending_match_settlement WHERE match_id=t.match_id)
 OR EXISTS(SELECT FROM early_telegram_vote WHERE telegram_poll_id=t.telegram_poll_id)
 OR EXISTS(SELECT FROM match_poll_attempt WHERE poll_id=t.id),
 'votes',(SELECT count(*) FROM stored),
 'revision_errors',CASE WHEN t.managed THEN (SELECT count(*) FROM latest l FULL JOIN stored v USING(user_id)
 WHERE (l.option_index IS NOT NULL OR v.user_id IS NOT NULL) AND
 (l.option_index,l.recorded_at) IS DISTINCT FROM (v.option_index,v.voted_at)) END,
 'points_errors',CASE WHEN t.dual AND t.final AND t.revision IS NOT NULL THEN
 (SELECT count(*) FROM stored WHERE (points,kind) IS DISTINCT FROM (expected_points,expected_kind)) END,
 'stakes',(SELECT count(*) FROM ranked),
 'profit_errors',CASE WHEN t.dual AND t.final AND t.frozen AND t.revision IS NOT NULL THEN
 (SELECT count(*) FROM stored WHERE profit IS DISTINCT FROM expected_profit) END,
 'ai_timely',EXISTS(SELECT 1 ` + aiForecastMatchFrom + ` WHERE p.id=t.id AND ` + aiTimelyForecast + `
 AND m.series_kind=f.series_kind AND m.series_size=f.series_size AND ` + aiTeamOrder + `<>0 AND ` + aiPollOrder + `<>0),
 'result_receipts',(SELECT count(*) FROM receipts)
) FROM target t`
