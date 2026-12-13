-- Which WhatsApp Business API a provider goes through: 1 Qontak, 2 Meta's
-- Cloud API, 3 Twilio. Every provider stored before is Qontak, so the default
-- keeps them as they were.
--
-- The other APIs reuse the provider's columns (client_id is Meta's WhatsApp
-- Business Account id or Twilio's Account SID, channel_integration_id the
-- number they send from), and credentials may now seal two secrets: Meta's
-- access token and its app secret, which checks webhook signatures.
ALTER TABLE whatsapp_providers ADD COLUMN kind SMALLINT NOT NULL DEFAULT 1;
