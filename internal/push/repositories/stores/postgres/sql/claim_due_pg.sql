-- The PostgreSQL claim: claim_due.sql's selection, with row locks.
--
-- Without FOR UPDATE SKIP LOCKED two workers at READ COMMITTED both run the
-- inner SELECT before either UPDATE commits, see the same rows, and the
-- second overwrites the first's claim token. SKIP LOCKED makes the second
-- take a smaller batch instead of a duplicate one.
--
-- $1 claim token, $2 now (ms), $3 stale-claim cutoff (ms), $4 limit
UPDATE push_deliveries
SET claim_token = $1,
    claimed_at = $2
WHERE id IN (
    SELECT id
    FROM push_deliveries
    WHERE outcome IN (1, 3)
      AND next_attempt_at <= $2
      AND (claim_token = '' OR claimed_at < $3)
    ORDER BY next_attempt_at
    LIMIT $4
    FOR UPDATE SKIP LOCKED
);
