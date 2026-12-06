-- How a destination is reached: by POSTing to its URL, or as the panel's Discord bot, whose
-- rows hold no URL ('').
ALTER TABLE webhooks ADD COLUMN transport TEXT NOT NULL DEFAULT 'webhook'
    CHECK (transport IN ('webhook', 'bot'));

-- The Discord channel a Discord destination posts in: chosen for a bot destination, and read
-- from Discord's answer to a post for a webhook one. NULL while unknown.
ALTER TABLE webhooks ADD COLUMN channel_id TEXT;

-- The bot posts in a channel through one destination at most, so no message arrives there twice.
CREATE UNIQUE INDEX webhooks_bot_channel ON webhooks (channel_id) WHERE transport = 'bot';
