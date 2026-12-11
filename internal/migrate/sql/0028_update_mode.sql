-- Whether a new Panmail release is installed as soon as it is found
-- ('automatic') or only when a super admin clicks to install it ('manual').
--
-- Nullable text, like content_redaction: NULL is "nobody has chosen" and reads
-- as manual, so an upgrade changes nothing about when a gateway restarts.
-- Automatic is the one that has to be chosen.
ALTER TABLE system_settings ADD COLUMN update_mode TEXT;
