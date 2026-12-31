-- The worker asks Qontak's broadcast log about accepted sends not yet known
-- to be delivered, read or failed, in case the webhook never came. This
-- index serves that look-up: by outcome, status and time sent.
CREATE INDEX IF NOT EXISTS idx_whatsapp_deliveries_awaiting
    ON whatsapp_deliveries (outcome, status, created_at);
