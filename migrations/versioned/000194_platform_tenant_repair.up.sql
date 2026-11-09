-- Migration: 000194_platform_tenant_repair
--
-- Tenant 10000 must be the platform organization (types.PlatformTenantID):
-- the bootstrap SuperAdmin joins it, platform routes act in it and the
-- built-in models are catalogued under it. On a fresh database it was not:
-- 000000 restarts tenants_id_seq at 10000, 000131 then takes nextval (10000)
-- for the default configuration profile, 000172 takes 10001 for the public
-- portal, and 000150's seed skipped because id 10000 already existed (its
-- INSERT also omits the NOT NULL column business, so it could not have run).
--
-- This migration always runs after them, so it alone makes a fresh install
-- right; 000131 and 000150 are left as they are (they are applied on every
-- existing database and golang-migrate never re-reads applied files).
--
--   * 10000 missing        -> insert the platform tenant.
--   * 10000 is a workspace -> nothing (existing databases, e.g. dev).
--   * 10000 is the config profile ->
--       - when only tenants.config_profile_id points at 10000: move the
--         profile to a new id, re-point config_profile_id, insert the
--         platform tenant at 10000;
--       - when any other column references tenant 10000 (rows written while
--         the database ran in the broken state: models, agents, settings,
--         members of "10000"): stop with an exception naming them. Built-in
--         models are the one exception: boot upserts them under 10000 for
--         the platform, so they stay where they are and do not block. Whether
--         such a row belongs to the profile or to the platform (built-in
--         models are upserted under 10000 at boot for the platform) cannot
--         be decided here; a human must sort them out first.
--   * 10000 of any other kind -> exception (unexpected).
--
-- Idempotent; the whole repair is one DO block, so a failure changes nothing.
DO $$
DECLARE
    platform_id CONSTANT INTEGER := 10000;
    old_kind    TEXT;
    profile_id  INTEGER;
    new_id      INTEGER;
    refs        TEXT := '';
    n           BIGINT;
    col         RECORD;
BEGIN
    SELECT kind INTO old_kind FROM tenants WHERE id = platform_id;

    IF FOUND AND old_kind = 'workspace' THEN
        RAISE NOTICE '[Migration 000194] tenant 10000 is a workspace (platform), nothing to do';
        RETURN;
    END IF;

    IF FOUND AND old_kind IS DISTINCT FROM 'config_profile' THEN
        RAISE EXCEPTION '[Migration 000194] tenant 10000 has kind %, expected workspace (the platform organization); fix it by hand', old_kind;
    END IF;

    IF FOUND THEN
        -- 10000 is the configuration profile. List every other reference to
        -- tenant 10000: integer columns named tenant_id / *_tenant_id /
        -- config_profile_id, text columns of those names holding '10000',
        -- and JSON tenant-id lists (*tenant_ids).
        FOR col IN
            SELECT c.table_name, c.column_name, c.data_type
              FROM information_schema.columns c
              JOIN information_schema.tables t
                ON t.table_schema = c.table_schema AND t.table_name = c.table_name
             WHERE c.table_schema = current_schema()
               AND t.table_type = 'BASE TABLE'
               AND (c.column_name = 'tenant_id' OR c.column_name LIKE '%\_tenant\_id'
                    OR c.column_name = 'config_profile_id' OR c.column_name LIKE '%tenant\_ids')
               AND NOT (c.table_name = 'tenants' AND c.column_name = 'config_profile_id')
             ORDER BY c.table_name, c.column_name
        LOOP
            IF col.table_name = 'models' AND col.column_name = 'tenant_id' THEN
                -- built-in models (config/builtin_models.yaml, upserted at
                -- every boot under types.DefaultBuiltinModelTenantID) belong
                -- to the platform whatever row holds id 10000: they stay.
                SELECT count(*) INTO n FROM models
                 WHERE tenant_id = platform_id AND NOT COALESCE(is_builtin, false);
            ELSIF col.data_type IN ('smallint', 'integer', 'bigint', 'numeric') THEN
                EXECUTE format('SELECT count(*) FROM %I WHERE %I = $1', col.table_name, col.column_name)
                   INTO n USING platform_id;
            ELSIF col.data_type IN ('json', 'jsonb') THEN
                EXECUTE format('SELECT count(*) FROM %I WHERE jsonb_typeof(%I::jsonb) = ''array'' AND %I::jsonb @> ''[10000]''::jsonb',
                               col.table_name, col.column_name, col.column_name)
                   INTO n;
            ELSIF col.data_type IN ('character varying', 'text', 'character') THEN
                EXECUTE format('SELECT count(*) FROM %I WHERE btrim(%I) = ''10000''', col.table_name, col.column_name)
                   INTO n;
            ELSE
                CONTINUE;
            END IF;
            IF n > 0 THEN
                refs := refs || format('%s.%s (%s rows); ', col.table_name, col.column_name, n);
            END IF;
        END LOOP;

        IF refs <> '' THEN
            RAISE EXCEPTION '[Migration 000194] tenant 10000 is the configuration profile, not the platform organization, and other rows reference it: %. Decide for each row whether it belongs to the profile or to the platform, move the profile to a new id by hand (see the header of this migration), then re-run migrations.', rtrim(refs, '; ');
        END IF;

        new_id := nextval('tenants_id_seq');
        UPDATE tenants SET id = new_id WHERE id = platform_id;
        UPDATE tenants SET config_profile_id = new_id WHERE config_profile_id = platform_id;
        RAISE NOTICE '[Migration 000194] configuration profile moved from tenant 10000 to %', new_id;
    END IF;

    -- Insert the platform tenant as 000150 meant to, on the default profile
    -- like any organization created by CreateTenant (profile columns copied,
    -- as SyncProfileSettings would).
    IF EXISTS (SELECT 1 FROM tenants
                WHERE deleted_at IS NULL AND kind = 'workspace' AND lower(btrim(name)) = 'superadmin') THEN
        RAISE EXCEPTION '[Migration 000194] another organization is already named SuperAdmin; rename it, then re-run migrations';
    END IF;

    SELECT id INTO profile_id FROM tenants
     WHERE kind = 'config_profile' AND deleted_at IS NULL ORDER BY id LIMIT 1;

    INSERT INTO tenants (id, name, description, business, status, kind, config_profile_id,
                         retriever_engines, web_search_config, parser_engine_config, retrieval_config, credentials)
    SELECT platform_id, 'SuperAdmin',
           'Tenant nền tảng: nơi SuperAdmin tạo và nuôi các KB công khai (Luật, Nghị định, ...) và chứa catalog model dùng chung.',
           '', 'active', 'workspace', p.id,
           COALESCE(p.retriever_engines, '{"engines": []}'::jsonb), p.web_search_config, p.parser_engine_config,
           p.retrieval_config, p.credentials
      FROM (SELECT 1) AS one
      LEFT JOIN tenants p ON p.id = profile_id;
    RAISE NOTICE '[Migration 000194] platform tenant 10000 (SuperAdmin) created, config profile %', profile_id;

    -- keep the sequence ahead of every id
    PERFORM setval('tenants_id_seq',
                   GREATEST((SELECT last_value FROM tenants_id_seq), (SELECT max(id) FROM tenants)), true);
END $$;
