-- What a queued mod change does: install (a version), uninstall, or enable or disable an installed
-- package. Only an uninstall reads the two removal options.
ALTER TABLE queued_mod_installs ADD COLUMN action TEXT NOT NULL DEFAULT 'install'
    CHECK (action IN ('install', 'uninstall', 'enable', 'disable'));
ALTER TABLE queued_mod_installs ADD COLUMN remove_orphans INTEGER NOT NULL DEFAULT 0;
ALTER TABLE queued_mod_installs ADD COLUMN remove_configs INTEGER NOT NULL DEFAULT 0;
