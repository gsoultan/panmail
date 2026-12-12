-- The PostgreSQL claim: claim_due.sql's selection, with row locks so two
-- workers at READ COMMITTED never take the same row.
--
-- A direct delivery is due when it is queued or retrying, its next attempt
-- time has come, and nobody holds it: no claim token, or a claim older than
-- the lease (a worker that died mid-send). Bulk deliveries have
-- next_attempt_at 0 and outcome settled by the bulk worker, so the
-- next_attempt_at > 0 test keeps them out. Oldest due first.
--
-- $1 claim token, $2 now (ms), $3 stale-claim cutoff (ms), $4 limit
UPDATE whatsapp_deliveries
SET claim_token = $1,
    claimed_at = $2
WHERE id IN (
    SELECT id
    FROM whatsapp_deliveries
    WHERE outcome IN (1, 3)
      AND next_attempt_at > 0
      AND next_attempt_at <= $2
      AND (claim_token = '' OR claimed_at < $3)
    ORDER BY next_attempt_at
    LIMIT $4
    FOR UPDATE SKIP LOCKED
);
