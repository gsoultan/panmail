-- The PostgreSQL bulk claim, with row locks: bulk sends still uploading their contact list or
-- waiting for Qontak to import it, whose next check has come and that no
-- live worker holds.
--
-- $1 claim token, $2 now (ms), $3 stale-claim cutoff (ms), $4 limit
UPDATE whatsapp_messages
SET claim_token = $1,
    claimed_at = $2
WHERE id IN (
    SELECT id
    FROM whatsapp_messages
    WHERE bulk_state IN (1, 2)
      AND next_check_at <= $2
      AND (claim_token = '' OR claimed_at < $3)
    ORDER BY next_check_at
    LIMIT $4
    FOR UPDATE SKIP LOCKED
);
