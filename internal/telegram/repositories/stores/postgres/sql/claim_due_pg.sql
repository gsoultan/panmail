-- The PostgreSQL claim: claim_due.sql's selection, with row locks so two
-- workers at READ COMMITTED never take the same row.
--
-- $1 claim token, $2 now (ms), $3 stale-claim cutoff (ms), $4 limit
UPDATE telegram_deliveries
SET claim_token = $1,
    claimed_at = $2
WHERE id IN (
    SELECT id
    FROM telegram_deliveries
    WHERE outcome IN (1, 3)
      AND next_attempt_at <= $2
      AND (claim_token = '' OR claimed_at < $3)
    ORDER BY next_attempt_at
    LIMIT $4
    FOR UPDATE SKIP LOCKED
);
