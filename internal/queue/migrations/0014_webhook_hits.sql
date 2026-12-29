-- The events a Webhook with a rate limit took in the last hour, by the hash of their key.
CREATE TABLE webhook_hits (
	ns text NOT NULL,
	webhook text NOT NULL,
	key bytea NOT NULL,
	ref text NOT NULL,
	at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX webhook_hits_key ON webhook_hits (ns, webhook, key, at);
