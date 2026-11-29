-- The servers an invite gives access to, with the invite's one role and permissions on each. It
-- replaces invites.instance_id, which held a single server and is left NULL from here on. As
-- with that column, an invite goes when the last server it names is deleted.
CREATE TABLE invite_instances (
    invite_id   TEXT NOT NULL REFERENCES invites (id) ON DELETE CASCADE,
    instance_id TEXT NOT NULL REFERENCES instances (id) ON DELETE CASCADE,
    PRIMARY KEY (invite_id, instance_id)
);

INSERT INTO invite_instances (invite_id, instance_id)
SELECT id, instance_id FROM invites WHERE instance_id IS NOT NULL;

UPDATE invites SET instance_id = NULL;

CREATE TRIGGER invite_instances_last_server_gone
AFTER DELETE ON invite_instances
WHEN NOT EXISTS (SELECT 1 FROM invite_instances WHERE invite_id = OLD.invite_id)
BEGIN
    DELETE FROM invites WHERE id = OLD.invite_id;
END;
